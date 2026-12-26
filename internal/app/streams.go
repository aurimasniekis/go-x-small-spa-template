package app

import (
	"context"
	"net/http"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/changefeed"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

type scopeKey struct{}

// withScope keeps the scope of a stream's API token on its context. A scope
// never changes, so it is read once; what the owner holds is asked for every
// change.
func (a *App) withScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := webapi.PrincipalFrom(r.Context()); ok && p.FromToken() {
			t, err := a.tokens.Get(r.Context(), p.TokenID)
			if err != nil {
				_ = apperr.WriteProblem(w, r, err)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, t.Scope.Permissions))
		}
		next.ServeHTTP(w, r)
	})
}

// mayHear says of every change whether a stream's caller may be told of it
// now. The caller's permissions are those of when the stream opened, so it
// asks again. The answer comes from memory: many open streams cost no query.
func (a *App) mayHear(kinds map[string]rbac.Permission) func(context.Context, changefeed.Change) bool {
	return func(ctx context.Context, c changefeed.Change) bool {
		perm, known := kinds[c.Type]
		p, ok := webapi.PrincipalFrom(ctx)
		if !known || !ok || !a.rights.Load().Allowed(p.UserID, identity.Domain, perm) {
			return false
		}
		if !p.FromToken() {
			return true
		}
		// Without a scope on the context a token hears nothing.
		scope, _ := ctx.Value(scopeKey{}).([]rbac.Permission)
		return rbac.Covers(scope, []rbac.Permission{perm})
	}
}
