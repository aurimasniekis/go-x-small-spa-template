package httpapi

import (
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/mcpserver"
)

// The request bodies of the sign-in API, which go-x auth/webapi does not
// export.
type (
	// LoginInput signs in with a password.
	LoginInput struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	// SecondFactorInput is a TOTP code or a recovery code.
	SecondFactorInput struct {
		Code         string `json:"code,omitempty"`
		RecoveryCode string `json:"recovery_code,omitempty"`
	}
	// ReauthInput proves again who is signed in.
	ReauthInput struct {
		Password     string `json:"password,omitempty"`
		Code         string `json:"code,omitempty"`
		RecoveryCode string `json:"recovery_code,omitempty"`
	}
	// ChangePasswordInput sets a new password.
	ChangePasswordInput struct {
		CurrentPassword string `json:"current_password,omitempty" doc:"Not needed by an account without a password"`
		NewPassword     string `json:"new_password"`
	}
	// CodeInput is a code of the authenticator app.
	CodeInput struct {
		Code string `json:"code"`
	}
	// IssueTokenInput creates an API token.
	IssueTokenInput struct {
		Name        string            `json:"name"`
		Permissions []rbac.Permission `json:"permissions,omitempty" doc:"At most the caller's own; empty: all of them"`
		ExpiresIn   int64             `json:"expires_in,omitempty" doc:"Lifetime in seconds, at most 365 days; default 30 days"`
	}
	// Revoked counts ended sessions.
	Revoked struct {
		Revoked int `json:"revoked"`
	}
	// IdentityList is the caller's linked single sign-on identities.
	IdentityList struct {
		Identities []webapi.IdentityInfo `json:"identities"`
	}
	// SSOLinkStart is the answer to starting a link flow.
	SSOLinkStart struct {
		URL string `json:"url" doc:"The provider's address; the browser navigates to it"`
	}
)

type authDoc struct {
	id, method, path, summary, description string
	in, out                                reflect.Type
	status                                 int
	public                                 bool
	query                                  []string
}

// AddAuthDocs describes the sign-in API (go-x auth/webapi, mounted at /auth)
// in the OpenAPI document, for the interface's generated types. The endpoints
// are served by go-x, not by huma: these entries only document them.
func AddAuthDocs(ops *Operations, tokens bool) {
	me, conf := reflect.TypeFor[webapi.Me](), reflect.TypeFor[webapi.Confirmation]()
	const recent = "Needs a recent sign-in: answers reauth_required (or mfa_required) otherwise, see reauthenticate."
	docs := []authDoc{
		{id: "get-me", method: "GET", path: "/me", summary: "Who is signed in", description: "Also for visitors: authenticated is false then. Holds the CSRF token that unsafe requests send as X-CSRF-Token.", out: me, public: true},
		{id: "login", method: "POST", path: "/login", summary: "Sign in with a password", description: "With two-factor authentication on, limited is true until login-second-factor succeeds.", in: reflect.TypeFor[LoginInput](), out: me, public: true},
		{id: "login-second-factor", method: "POST", path: "/login/2fa", summary: "Finish signing in with a second factor", in: reflect.TypeFor[SecondFactorInput](), out: me},
		{id: "logout", method: "POST", path: "/logout", summary: "Sign out", status: 204},
		{id: "logout-others", method: "POST", path: "/logout/others", summary: "End my other sessions", out: reflect.TypeFor[Revoked]()},
		{id: "reauthenticate", method: "POST", path: "/reauth", summary: "Prove again who is signed in", description: "Answers a reauth_required or mfa_required problem.", in: reflect.TypeFor[ReauthInput](), out: me},
		{id: "change-password", method: "POST", path: "/password", summary: "Change my password", description: recent + " Ends the other sessions.", in: reflect.TypeFor[ChangePasswordInput](), out: me},
		{id: "enroll-two-factor", method: "POST", path: "/2fa/enroll", summary: "Start turning two-factor authentication on", description: recent, out: reflect.TypeFor[webapi.Enrollment]()},
		{id: "confirm-two-factor", method: "POST", path: "/2fa/confirm", summary: "Turn two-factor authentication on", description: "The answer holds the recovery codes, which are not shown again.", in: reflect.TypeFor[CodeInput](), out: conf},
		{id: "disable-two-factor", method: "POST", path: "/2fa/disable", summary: "Turn two-factor authentication off", description: recent, status: 204},
		{id: "regenerate-recovery-codes", method: "POST", path: "/2fa/recovery-codes", summary: "Replace my recovery codes", description: recent, out: conf},
		{id: "list-sessions", method: "GET", path: "/sessions", summary: "List my sessions", out: reflect.TypeFor[[]webapi.SessionInfo]()},
		{id: "revoke-session", method: "DELETE", path: "/sessions/{id}", summary: "End one of my sessions", status: 204},
		{id: "list-identities", method: "GET", path: "/identities", summary: "List my linked single sign-on identities", out: reflect.TypeFor[IdentityList]()},
		{id: "unlink-identity", method: "DELETE", path: "/identities/{id}", summary: "Unlink a single sign-on identity", description: recent + " 409 for the only way to sign in.", status: 204},
		{id: "start-sso", method: "GET", path: "/sso/{provider}/start", summary: "Sign in with single sign-on", description: "A browser navigation, not a fetch. With reauth=1 it reauthenticates the signed-in user. Errors land on /sign-in?sso_error=<reason>.", status: 303, public: true, query: []string{"next", "reauth"}},
		{id: "finish-sso", method: "GET", path: "/sso/{provider}/callback", summary: "Single sign-on callback", description: "The redirect URI to register at the identity provider.", status: 303, public: true, query: []string{"state", "code", "iss", "error", "error_description"}},
		{id: "link-sso", method: "POST", path: "/sso/{provider}/link", summary: "Link a single sign-on identity", description: recent + " The browser then navigates to url.", out: reflect.TypeFor[SSOLinkStart](), query: []string{"next"}},
	}
	if tokens {
		docs = append(docs,
			authDoc{id: "list-tokens", method: "GET", path: "/tokens", summary: "List my API tokens", out: reflect.TypeFor[[]webapi.TokenInfo]()},
			authDoc{id: "issue-token", method: "POST", path: "/tokens", summary: "Create an API token", description: recent + " The answer holds the token, which is not shown again.", in: reflect.TypeFor[IssueTokenInput](), out: reflect.TypeFor[webapi.IssuedToken](), status: 201},
			authDoc{id: "revoke-token", method: "DELETE", path: "/tokens/{id}", summary: "Revoke one of my API tokens", status: 204})
	}
	ops.docs = append(ops.docs, func(api huma.API) {
		doc := api.OpenAPI()
		media := func(t reflect.Type) map[string]*huma.MediaType {
			return map[string]*huma.MediaType{"application/json": {Schema: doc.Components.Schemas.Schema(t, true, "")}}
		}
		str := &huma.Schema{Type: "string"}
		for _, d := range docs {
			op := &huma.Operation{OperationID: d.id, Method: d.method, Path: "/auth" + d.path, Summary: d.summary, Description: d.description,
				Tags: []string{"Sign-in"}, Extensions: map[string]any{mcpserver.ExtClass: "excluded"},
				Responses: map[string]*huma.Response{"default": {Description: "Error", Content: map[string]*huma.MediaType{
					"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ProblemError"}},
				}}}}
			if !d.public {
				op.Security = []map[string][]string{{"session": {}}}
			}
			if d.in != nil {
				op.RequestBody = &huma.RequestBody{Required: true, Content: media(d.in)}
			}
			status := max(d.status, 200)
			res := &huma.Response{Description: http.StatusText(status)}
			if d.out != nil {
				res.Content = media(d.out)
			}
			op.Responses[strconv.Itoa(status)] = res
			for part := range strings.SplitSeq(d.path, "/") {
				if name, ok := strings.CutPrefix(part, "{"); ok {
					op.Parameters = append(op.Parameters, &huma.Param{Name: strings.TrimSuffix(name, "}"), In: "path", Required: true, Schema: str})
				}
			}
			for _, q := range d.query {
				op.Parameters = append(op.Parameters, &huma.Param{Name: q, In: "query", Schema: str})
			}
			doc.AddOperation(op)
		}
	})
}
