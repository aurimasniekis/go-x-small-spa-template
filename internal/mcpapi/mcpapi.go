// Package mcpapi serves the HTTP API's operations as tools over the Model
// Context Protocol. A call runs through the API's own handler with the
// caller's API token, so permissions, validation and audit are the API's.
package mcpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/mcpserver"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/drain"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Path is where the MCP server is served.
const Path = "/mcp"

const instructions = "These tools are the HTTP API of " + config.Title + ", called with your API token: you can do exactly what the token may do, nothing more.\n\n" +
	"Lists that answer next_cursor have more: pass it as cursor. An update of a resource with an etag takes it as If-Match."

// Server is the MCP server and its activity log.
type Server struct {
	st  *store.Store
	log *slog.Logger
	srv *mcpserver.Server
}

// New returns the service. Build must run before it serves anything.
func New(st *store.Store, log *slog.Logger) *Server { return &Server{st: st, log: log} }

// Build makes the tools from the OpenAPI document and returns the handler. It
// goes behind middleware that accepts API tokens only. api is the API's
// handler with authentication.
func (s *Server) Build(openapi any, api http.Handler, version string) (http.Handler, error) {
	doc, err := json.Marshal(openapi)
	if err != nil {
		return nil, err
	}
	tools, err := mcpserver.FromOpenAPI(doc)
	if err != nil {
		return nil, fmt.Errorf("mcp tools: %w", err)
	}
	s.srv, err = mcpserver.New(&mcp.Implementation{Name: config.Name, Title: config.Title, Version: version}, tools,
		mcpserver.InProcess(api, mcpserver.WithPathPrefix(httpapi.Prefix)),
		mcpserver.WithInstructions(instructions),
		mcpserver.WithLogger(s.log),
		mcpserver.WithToolFilter(s.offered),
		mcpserver.WithObserver(s.observe),
	)
	if err != nil {
		return nil, err
	}
	s.srv.MCP().AddReceivingMiddleware(endListens)
	h := s.srv.Handler(mcpserver.HandlerOptions{
		Realm: config.Name,
		Authenticate: func(r *http.Request) bool {
			p, ok := webapi.PrincipalFrom(r.Context())
			return ok && p.FromToken()
		},
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := audit.MetaFrom(r.Context())
		m.Via = "mcp"
		h.ServeHTTP(w, r.WithContext(audit.WithMeta(r.Context(), m)))
	}), nil
}

// endListens completes subscriptions/listen streams when the server begins to
// shut down, which would otherwise wait for them until its deadline.
func endListens(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "subscriptions/listen" {
			return next(ctx, method, req)
		}
		ctx, cancel := drain.Context(ctx)
		defer cancel()
		return next(ctx, method, req)
	}
}

func enabled(v settings.MCPValues, t mcpserver.Tool) bool {
	return !slices.Contains(v.DisabledTools, t.Name) && (!v.ReadOnly || t.Class.String() == "read")
}

// offered shows a caller the tools its token may use, as far as the settings
// go. It also runs before every call.
func (s *Server) offered(ctx context.Context, t mcpserver.Tool) bool {
	p, ok := webapi.PrincipalFrom(ctx)
	if !ok {
		return false
	}
	if t.Permission != "" {
		object, action, ok := strings.Cut(t.Permission, ":")
		if !ok || !p.Can(rbac.Permission{Object: object, Action: action}) {
			return false
		}
	}
	v, err := settings.MCP.Get(ctx, s.st.Read())
	if err != nil {
		s.log.ErrorContext(ctx, "mcp: read the settings", "error", err)
		return false
	}
	return enabled(v, t)
}

func (s *Server) observe(ctx context.Context, c mcpserver.CallInfo) {
	p, _ := webapi.PrincipalFrom(ctx)
	ctx = context.WithoutCancel(ctx) // a client that hangs up is logged too
	id, err := ulid.NewPrefixed("mcp")
	if err == nil {
		err = s.st.Tx(ctx, "mcp.call", func(tx *sqlitedb.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_calls (id, at, user_id, username, token_id, tool, outcome, status, duration_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, tx.NowMillis(), p.UserID, p.Username, p.TokenID, c.Tool, string(c.Outcome), c.Status, c.Duration.Milliseconds()); err != nil {
				return err
			}
			return s.st.Notify(ctx, tx, store.Change{Kind: "mcp_call", Action: "create", ID: id})
		})
	}
	if err != nil {
		s.log.ErrorContext(ctx, "mcp: log a call", "tool", c.Tool, "error", err)
	}
}

// Tools lists every tool there is.
func (s *Server) Tools(ctx context.Context) ([]httpapi.MCPTool, error) {
	v, err := settings.MCP.Get(ctx, s.st.Read())
	if err != nil {
		return nil, err
	}
	out := []httpapi.MCPTool{}
	for _, t := range s.srv.Tools() {
		out = append(out, httpapi.MCPTool{Name: t.Name, Title: t.Title, Description: t.Description, Class: t.Class.String(), Permission: t.Permission, Enabled: enabled(v, t)})
	}
	return out, nil
}

// Calls lists tool calls, newest first.
func (s *Server) Calls(ctx context.Context, q httpapi.MCPCallQuery) ([]httpapi.MCPCall, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT id, at, user_id, username, token_id, tool, outcome, status, duration_ms FROM mcp_calls
		WHERE (?1 = '' OR tool = ?1) AND (?2 = '' OR user_id = ?2) AND (?3 = '' OR outcome = ?3) AND (?5 = '' OR (at, id) < (?4, ?5))
		ORDER BY at DESC, id DESC LIMIT ?6`, q.Tool, q.UserID, q.Outcome, q.BeforeAt, q.BeforeID, q.Limit)
	return store.Collect(rows, err, func(r *sql.Rows) (c httpapi.MCPCall, err error) {
		var at int64
		err = r.Scan(&c.ID, &at, &c.UserID, &c.Username, &c.TokenID, &c.Tool, &c.Outcome, &c.Status, &c.DurationMS)
		c.At = time.UnixMilli(at).UTC()
		return c, err
	})
}
