package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// asCaller runs f with the context of a signed-in administrator's request.
func asCaller(t *testing.T, s *apptest.Server, f func(context.Context)) {
	t.Helper()
	raw := issue(t, s.Admin(), "*", "*").Token
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	ran := false
	app.Authenticate(s.App)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ran = true
		f(r.Context())
	})).ServeHTTP(httptest.NewRecorder(), r)
	if !ran {
		t.Fatal("the request was not let in")
	}
}

func denied(t *testing.T, s *apptest.Server) []auditEvent {
	t.Helper()
	var log list[auditEvent]
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/audit-events?action=test.write", nil, &log)
	return log.Items
}

// A 401 or 403 that a change gives for a reason of its own is not recorded as
// the end of its caller's access. A refusal of the caller is, also wrapped.
func TestOnlyRefusedCallersAreRecordedAsSuch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		err    error
		reason string
	}{
		{"own 401", apperr.New(apperr.CodeUnauthenticated, "the other server wants a password"), ""},
		{"own 403", apperr.New(apperr.CodeForbidden, "only the owner may do this"), ""},
		{"access ended", fmt.Errorf("batch: %w", store.ErrAccessEnded), "access_ended"},
		{"permission removed", fmt.Errorf("batch: %w", store.ErrNotAllowed), "permission_removed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := apptest.New(t)
			asCaller(t, s, func(ctx context.Context) {
				err := s.Store.Tx(store.Require(ctx), "test.write", func(*sqlitedb.Tx) error { return tc.err })
				if apperr.CodeOf(err) != apperr.CodeOf(tc.err) {
					t.Errorf("answered %v", err)
				}
			})
			got := denied(t, s)
			if tc.reason == "" {
				if len(got) != 0 {
					t.Errorf("recorded %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Outcome != "denied" || got[0].Reason != tc.reason {
				t.Errorf("recorded %+v, want %s", got, tc.reason)
			}
		})
	}
}

// A refused change is recorded also when its caller has hung up by then.
func TestRefusalIsRecordedAfterHangUp(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	asCaller(t, s, func(ctx context.Context) {
		ctx, hangUp := context.WithCancel(ctx)
		defer hangUp()
		ctx = store.WithConfirm(ctx, func(context.Context, *sqlitedb.Tx, []rbac.Permission) error {
			hangUp()
			return store.ErrNotAllowed
		})
		err := s.Store.Tx(store.Require(ctx), "test.write", func(*sqlitedb.Tx) error { return nil })
		if apperr.CodeOf(err) != apperr.CodeForbidden {
			t.Errorf("answered %v", err)
		}
	})
	if got := denied(t, s); len(got) != 1 || got[0].Reason != "permission_removed" {
		t.Errorf("recorded %+v", got)
	}
}
