// Package httpapi is the HTTP API: operations, their access rules and the
// OpenAPI document generated from them.
package httpapi

import (
	"context"
	"encoding/json"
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
	case r.colon():
		// Written as text it would read as another permission: it is none.
		if err := Authorize(ctx, ""); err != nil {
			return err
		}
		return apperr.New(apperr.CodeForbidden, "this needs the permission %s", r.perm)
	default:
		return Authorize(ctx, r.perm.String())
	}
}

// colon says that the object of the rule's permission has one. The first colon
// of a permission's text separates object and action.
func (r Rule) colon() bool { return strings.Contains(r.perm.Object, ":") }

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

// permissionKey holds, in Metadata, the x-mcp-permission that an operation asks
// for itself. humakit writes only the one of the rule.
const permissionKey = "httpapi.permission"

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
	api.OpenAPI().OnAddOperation = append(api.OpenAPI().OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		if permission, ok := op.Metadata[permissionKey]; ok {
			op.Extensions[mcpserver.ExtPermission] = permission
		}
	})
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
//
// The operation is also a tool of the MCP server, named after its ID in
// snake_case. Its x-mcp-class and x-mcp-tool extensions change the class and
// the name. The tool of a Can rule needs the rule's permission, whatever
// x-mcp-permission says; a SignedIn or Public operation may ask for one there.
func Add[I, O any](ops *Operations, op huma.Operation, rule Rule, h func(context.Context, *I) (*O, error)) {
	if f := hiddenEmbed(reflect.TypeFor[I]()); f != "" {
		panic(fmt.Sprintf("httpapi: %s embeds %s, whose parameters huma would ignore; export it", op.OperationID, f))
	}
	if rule.colon() {
		panic(fmt.Sprintf("httpapi: %s: the object of a permission has no colon, but %q has one", op.OperationID, rule.perm.Object))
	}
	// Every operation is also a tool of the MCP server (/mcp), which
	// calls it as the caller, so the rule above holds there too.
	class, set := extension(op, mcpserver.ExtClass)
	if !set {
		class = mcpClass(op.Method)
		if rule.public {
			class = string(mcpserver.ClassExcluded) // for pages before signing in
		}
	} else if known, ok := mcpserver.ParseClass(class); ok {
		class = string(known) // mcpserver takes any case, humakit does not
	}
	// Clients and the disabled_tools setting know tools by name.
	tool, set := extension(op, mcpserver.ExtTool)
	if !set {
		tool = toolName(op.OperationID)
	}
	mcpRule := rule.humakit().MCP(class, tool)
	// An own permission can only narrow who gets the tool: a call still has
	// to pass the rule. Beside the permission of a rule it has no place.
	var permission string
	if rule.perm == (rbac.Permission{}) {
		permission, _ = extension(op, mcpserver.ExtPermission)
	}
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
	if permission != "" {
		op.Metadata[permissionKey] = permission
	}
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

// extension is the text that the document would show for an extension the
// operation sets, so that a typed value such as mcpserver.ClassExcluded means
// what it says. Anything but a text stops the start.
func extension(op huma.Operation, name string) (string, bool) {
	value, set := op.Extensions[name]
	if !set {
		return "", false
	}
	var text string
	b, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(b, &text)
	}
	if err != nil || text == "" {
		panic(fmt.Sprintf("httpapi: %s: %s must be a non-empty string, not %#v", op.OperationID, name, value))
	}
	return text, true
}

// toolName is the operation ID in snake_case, as mcpserver names a tool that
// has no x-mcp-tool: listThings and list-things are list_things.
func toolName(id string) string {
	var b strings.Builder
	lower := false // the last rune was a small letter or a digit
	for _, r := range id {
		switch {
		case r >= 'A' && r <= 'Z':
			if lower {
				b.WriteByte('_')
			}
			b.WriteRune(r - 'A' + 'a')
			lower = false
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lower = true
		default:
			if lower {
				b.WriteByte('_')
			}
			lower = false
		}
	}
	return strings.TrimSuffix(b.String(), "_")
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
