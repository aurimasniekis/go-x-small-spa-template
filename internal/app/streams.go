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

// listener is who reads one change stream, with the answers given so far. Only
// the stream's own goroutine uses it.
type listener struct {
	userID    string
	fromToken bool
	scope     []rbac.Permission // of the token; it never changes
	gen       uint64            // of the answers
	may       map[rbac.Permission]bool
}

type listenerKey struct{}

// withListener puts the listener of a stream on its context.
func (a *App) withListener(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := webapi.PrincipalFrom(r.Context()); ok {
			l := &listener{userID: p.UserID, fromToken: p.FromToken(), may: map[rbac.Permission]bool{}}
			if l.fromToken {
				var err error
				if l.scope, err = a.tokenScope(r.Context(), p.TokenID); err != nil {
					_ = apperr.WriteProblem(w, r, err)
					return
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), listenerKey{}, l))
		}
		next.ServeHTTP(w, r)
	})
}

// mayHear says of every change whether a stream's caller may be told of it
// now. The caller's permissions are those of when the stream opened, so it
// asks again, once per permission until the roles are loaded anew.
func (a *App) mayHear(kinds map[string]rbac.Permission) func(context.Context, changefeed.Change) bool {
	return func(ctx context.Context, c changefeed.Change) bool {
		perm, known := kinds[c.Type]
		l, ok := ctx.Value(listenerKey{}).(*listener)
		if !known || !ok {
			return false
		}
		engine, gen, ok := a.rights.current(ctx)
		if !ok {
			return false
		}
		if gen != l.gen {
			clear(l.may)
			l.gen = gen
		}
		may, asked := l.may[perm]
		if !asked {
			may = engine.Allowed(l.userID, identity.Domain, perm) &&
				(!l.fromToken || rbac.Covers(l.scope, []rbac.Permission{perm}))
			l.may[perm] = may
		}
		return may
	}
}
