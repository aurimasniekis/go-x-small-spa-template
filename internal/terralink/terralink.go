// Package terralink is the server's TerraLink Link: Terraform manages settings,
// webhooks and the resources of modules through the same services as the API,
// with the caller's API token and permissions.
package terralink

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/gateway"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/protocol"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Prefix is where the gateway is served.
const Prefix = "/terralink"

// Discovery is where the gateway describes the Links it serves.
const Discovery = protocol.WellKnownPath

// Version is the contract's version. Any change to the definitions,
// including their documentation, is a new contract: raise it then.
const Version = "1.0.0"

// New defines and freezes the Link. Each of add defines the resources of one
// module.
func New(add ...func(*link.Link) error) (*link.Frozen, error) {
	l := link.New(link.Info{
		ID:            config.Ident(),
		Name:          config.Title,
		Version:       Version,
		Summary:       "Manages " + config.Title + ".",
		DescriptionMD: "This Link manages what the web interface manages, with the same checks, permissions and audit log.",
		AuthNotesMD: "Create an API token in " + config.Title + " and send it as `Authorization: Bearer <token>` in the provider block's " +
			"`headers`. The token needs `terralink:manage` and the permission of what it changes, such as `settings:manage`.",
	})
	for _, f := range add {
		if err := f(l); err != nil {
			return nil, err
		}
	}
	return l.Freeze()
}

// Describe lists what the Link offers; publicURL is the server's.
func Describe(f *link.Frozen, publicURL string) httpapi.TerraLinkInfo {
	info := httpapi.TerraLinkInfo{ID: f.ID(), Name: f.Name(), Version: f.Version(), Endpoint: publicURL,
		Resources: []httpapi.TerraLinkType{}, DataSources: []httpapi.TerraLinkType{}}
	doc := f.Document()
	for id, r := range doc.Resources {
		t := describeType(id, r.Docs, r.Attributes)
		if r.Lifecycle.Import {
			t.ImportID = r.Identity.ImportIDDescription
		}
		info.Resources = append(info.Resources, t)
	}
	for id, d := range doc.DataSources {
		info.DataSources = append(info.DataSources, describeType(id, d.Docs, d.Attributes))
	}
	byName := func(a, b httpapi.TerraLinkType) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(info.Resources, byName)
	slices.SortFunc(info.DataSources, byName)
	return info
}

// typeName is what a type of the Link is called in Terraform.
func typeName(id string) string { return "tl_" + config.Ident() + "_" + id }

// public says whether a request is for discovery or the schema, which
// describe the API, hold no data, and Terraform fetches before it has a token.
func public(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	return p == Discovery || strings.HasPrefix(p, Prefix+"/v1/links/") && (strings.HasSuffix(p, "/schema") || strings.Contains(p, "/schemas/"))
}

// Handler serves the gateway under Prefix and its discovery document. Put it
// behind the server's authentication: discovery and the schema are open, and
// everything else needs a signed-in caller, whose permissions each operation
// checks.
func Handler(frozen *link.Frozen, log *slog.Logger) (http.Handler, error) {
	g, err := gateway.New([]*link.Frozen{frozen}, gateway.WithLogger(log))
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !public(r) {
			if _, ok := webapi.PrincipalFrom(r.Context()); !ok {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("WWW-Authenticate", "Bearer")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(protocol.ErrorResponse{Diagnostics: []protocol.Diagnostic{{
					Severity: "error", Code: protocol.CodeUnauthenticated,
					Summary: "Send an API token",
					Detail:  "Create one with terralink:manage in the web interface and put Authorization = \"Bearer <token>\" in the provider's headers.",
				}}})
				return
			}
		}
		g.ServeHTTP(w, r)
	}), nil
}

// Allow checks the permission of the signed-in principal, who must also hold
// terralink:manage: a token made for scripts does not manage configuration
// through Terraform unless it was given that. Changes are made with the context
// it returns, which has both permissions checked again where they are stored.
func Allow(ctx context.Context, perm rbac.Permission) (context.Context, error) {
	p, ok := webapi.PrincipalFrom(ctx)
	switch {
	case !ok:
		return ctx, link.Errorf(protocol.CodeUnauthenticated, "send an API token as Authorization: Bearer <token>")
	case p.Limited:
		return ctx, link.Errorf(protocol.CodeUnauthenticated, "the session's second factor is missing")
	case !p.Can(identity.TerraLinkManage):
		return ctx, link.Errorf(protocol.CodePermissionDenied, "the API token lacks the permission %s", identity.TerraLinkManage)
	case !p.Can(perm):
		return ctx, link.Errorf(protocol.CodePermissionDenied, "the API token lacks the permission %s", perm)
	}
	return store.Require(ctx, identity.TerraLinkManage, perm), nil
}

// Fail turns a service error into the protocol's: field errors point at the
// attribute they concern, and unexpected errors are logged, not shown. attrs
// are the resource's attributes, or nil.
func Fail(ctx context.Context, log *slog.Logger, what string, err error, attrs map[string]*schema.Attribute) error {
	if err == nil {
		return nil
	}
	var le *link.Error
	if errors.As(err, &le) {
		return err
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		log.ErrorContext(ctx, "terralink: "+what, "error", err)
		return err
	}
	switch ae.Code {
	case apperr.CodeNotFound:
		return link.NotFound("%s", ae.Message)
	case apperr.CodeAlreadyExists, apperr.CodeConflict, apperr.CodePrecondition:
		return link.Conflict("%s", ae.Message)
	case apperr.CodeForbidden:
		return link.Errorf(protocol.CodePermissionDenied, "%s", ae.Message)
	case apperr.CodeUnauthenticated:
		return link.Errorf(protocol.CodeUnauthenticated, "%s", ae.Message)
	case apperr.CodeInvalid:
		if len(ae.Fields) > 0 {
			f := ae.Fields[0]
			var more []string
			for _, o := range ae.Fields[1:] {
				more = append(more, o.Field+": "+o.Message)
			}
			return link.InvalidArgument(path(f.Field, attrs), f.Field+": "+f.Message, strings.Join(more, "\n"))
		}
		return link.InvalidArgument("", ae.Message, "")
	}
	log.ErrorContext(ctx, "terralink: "+what, "error", err)
	return err
}

// path is the attribute a service's field name concerns, such as
// /publishing for publishing.privacy, or none when the Link has no such
// attribute.
func path(field string, attrs map[string]*schema.Attribute) string {
	top := field
	if i := strings.IndexAny(top, ".["); i >= 0 {
		top = top[:i]
	}
	if _, ok := attrs[top]; ok {
		return "/" + top
	}
	return ""
}

// canonical is a value's JSON with sorted keys and no spacing, to compare.
func canonical(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var any any
	if json.Unmarshal(b, &any) != nil {
		return string(b)
	}
	out, _ := json.Marshal(any) // maps marshal with sorted keys
	return string(out)
}

// Ptr returns a pointer to v, for optional attributes.
func Ptr[T any](v T) *T { return &v }

// Deref returns what p points to, or the zero value.
func Deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// OptionalList is an optional collection attribute: null while the
// configuration has none and the server has none either.
func OptionalList[T any](server, prior []T) []T {
	if len(server) == 0 && prior == nil {
		return nil
	}
	if server == nil {
		return []T{}
	}
	return server
}

// configDecoder is the configuration of a request, for write-only values.
type configDecoder interface{ Decode(any) error }
