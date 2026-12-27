// Package httpapi is the HTTP API: operations, their access rules and the
// OpenAPI document generated from them.
package httpapi

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/humakit"
	"github.com/aurimasniekis/go-x/mcpserver"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Prefix is the path of the API.
const Prefix = "/api/v1"

// CookieName is the name of the session cookie.
//
//nolint:gochecknoglobals // constant
var CookieName = config.Ident() + "_session"

// Rule says who may call an operation. The zero Rule lets nobody in.
type Rule struct {
	public, signedIn bool
	perm             rbac.Permission
}

// Public allows everyone, SignedIn every user, and Can the holders of perm.
func Public() Rule                  { return Rule{public: true} }
func SignedIn() Rule                { return Rule{signedIn: true} }
func Can(perm rbac.Permission) Rule { return Rule{perm: perm} }

// Authorize says whether the caller of ctx is signed in and holds permission,
// written object:action; "" asks for no particular one. Operations, plain
// handlers and the MCP server all ask here.
func Authorize(ctx context.Context, permission string) error {
	p, ok := webapi.PrincipalFrom(ctx)
	switch {
	case !ok:
		return apperr.New(apperr.CodeUnauthenticated, "sign in or send an API token")
	case p.Limited:
		return apperr.New(apperr.CodeMFARequired, "the second factor is missing")
	case permission == "":
		return nil
	}
	// Half a permission is none: a wildcard would hold it.
	object, action, _ := strings.Cut(permission, ":")
	if object != "" && action != "" && p.Can(rbac.Permission{Object: object, Action: action}) {
		return nil
	}
	return apperr.New(apperr.CodeForbidden, "this needs the permission %s", permission)
}

// Check authorizes the principal of ctx.
func (r Rule) Check(ctx context.Context) error {
	switch {
	case r.public:
		return nil
	case r.signedIn:
		return Authorize(ctx, "")
	default:
		return Authorize(ctx, r.perm.String())
	}
}

// humakit is the rule as go-x's registry takes it. The zero Rule stays zero,
// which the registry refuses.
func (r Rule) humakit() humakit.Rule {
	switch {
	case r.public:
		return humakit.Public()
	case r.signedIn:
		return humakit.SignedIn()
	case r.perm.Object == "" || r.perm.Action == "":
		return humakit.Rule{}
	default:
		return humakit.Can(r.perm)
	}
}

// Guard applies the rule to a plain handler, for streams and downloads.
func (r Rule) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := r.Check(req.Context()); err != nil {
			_ = apperr.WriteProblem(w, req, err)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// Operations registers the operations of every feature on one API.
type Operations struct {
	api      huma.API
	registry *humakit.Operations
}

// addedKey marks the operations that Add registered, in their Metadata, which
// is not published.
const addedKey = "httpapi.added"

// New makes the API on mux below Prefix. Every operation is then declared with
// Add, and Check runs after the last one.
func New(mux *http.ServeMux, version string) (*Operations, error) {
	humakit.Install() // huma's own errors are the server's problems too
	cfg := huma.DefaultConfig(config.Title, version)
	cfg.Info.Description = config.Description
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", humakit.SchemaNamer)
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: CookieName, Description: "Browser session; unsafe requests also need X-CSRF-Token."},
		"token":   {Type: "http", Scheme: "bearer", Description: "API token."},
	}
	cfg.Servers = []*huma.Server{{URL: Prefix}}
	cfg.DocsPath = ""
	cfg.OpenAPIPath = ""  // Document serves it, with the sign-in API
	cfg.CreateHooks = nil // no $schema property and Link header in every answer
	api := humago.NewWithPrefix(mux, Prefix, cfg)
	// Check cannot see a hidden operation, so one registered past Add is also
	// refused when it is called.
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		if ctx.Operation().Metadata[addedKey] == nil {
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "this operation is not available")
			return
		}
		next(ctx)
	})
	registry, err := humakit.NewOperations(api, Authorize)
	if err != nil {
		return nil, err
	}
	return &Operations{api: api, registry: registry}, nil
}

// API is the API the operations are registered on.
func (ops *Operations) API() huma.API { return ops.api }

// Check fails when the document has an operation that Add did not register,
// which no rule protects.
func (ops *Operations) Check() error { return ops.registry.Check() }

// Add declares an operation. A handler returns apperr errors; any other error
// becomes an opaque 500. Like huma.Register it panics on a programmer's error,
// such as the zero Rule or an operation ID used twice.
func Add[I, O any](ops *Operations, op huma.Operation, rule Rule, h func(context.Context, *I) (*O, error)) {
	if f := hiddenEmbed(reflect.TypeFor[I]()); f != "" {
		panic(fmt.Sprintf("httpapi: %s embeds %s, whose parameters huma would ignore; export it", op.OperationID, f))
	}
	// Every operation is also a tool of the MCP server (/mcp), which
	// calls it as the caller, so the rule above holds there too.
	class, set := op.Extensions[mcpserver.ExtClass].(string)
	if !set {
		class = mcpClass(op.Method)
		if rule.public {
			class = "excluded" // for pages before signing in
		}
	}
	// Tool names keep their underscores: clients and the disabled_tools
	// setting know them so.
	mcpRule := rule.humakit().MCP(class, strings.ReplaceAll(op.OperationID, "-", "_"))
	if !rule.public {
		op.Security = []map[string][]string{{"session": {}}, {"token": {}}}
		if rule.perm != (rbac.Permission{}) {
			op.Description = joinParagraphs(op.Description, "Requires `"+rule.perm.String()+"`.")
		}
	}
	op.Metadata = maps.Clone(op.Metadata)
	if op.Metadata == nil {
		op.Metadata = map[string]any{}
	}
	op.Metadata[addedKey] = true
	humakit.Add(ops.registry, op, mcpRule, func(ctx context.Context, in *I) (*O, error) {
		if !rule.public {
			// Asked again in the transaction of a change: see store.Tx.
			var need []rbac.Permission
			if rule.perm != (rbac.Permission{}) {
				need = []rbac.Permission{rule.perm}
			}
			ctx = store.Require(ctx, need...)
		}
		out, err := h(ctx, in)
		if err != nil {
			return nil, humakit.Problem(err)
		}
		return out, nil
	})
}

// mcpClass says what calling an operation does: reads change nothing,
// deletes cannot be undone.
func mcpClass(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return "read"
	case http.MethodDelete:
		return "destructive"
	}
	return "write"
}

// hiddenEmbed names the first embedded struct of t with an unexported type.
func hiddenEmbed(t reflect.Type) string {
	if t.Kind() != reflect.Struct {
		return ""
	}
	for i := range t.NumField() {
		if f := t.Field(i); f.Anonymous && !f.IsExported() {
			return f.Name
		}
	}
	return ""
}

func joinParagraphs(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n\n" + b
}
