package identity_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

func newUsers(t *testing.T, db *store.Store) (*identity.Users, *token.Manager[webapi.TokenScope]) {
	t.Helper()
	accounts := identity.NewStore(db, identity.RoleViewer)
	hasher, err := password.New()
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := session.NewManager(sqlstore.Sessions(db.DB))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := token.NewManager[webapi.TokenScope](token.MustFormat("test", "at"), identity.NewTokens(accounts))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := rbac.New(t.Context(), identity.Policy(nil), accounts)
	if err != nil {
		t.Fatal(err)
	}
	users, err := identity.NewUsers(accounts, hasher, sessions, tokens, engine)
	if err != nil {
		t.Fatal(err)
	}
	return users, tokens
}

// The API's own schema refuses a long name to show first, so this is what
// others that make and change accounts get.
func TestLongDisplayNameNamesItsField(t *testing.T) {
	users, _ := newUsers(t, storetest.Open(t))
	ctx := store.System(t.Context(), "test")
	in := identity.UserInput{Username: "bob", DisplayName: strings.Repeat("a", 201)}
	refused := func(err error) {
		t.Helper()
		var e *apperr.Error
		if !errors.As(err, &e) || len(e.Fields) != 1 || e.Fields[0].Field != "display_name" {
			t.Errorf("refused with %v, want the field display_name", err)
		}
	}
	_, err := users.Create(ctx, in)
	refused(err)
	u, err := users.Create(ctx, identity.UserInput{Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = users.Update(ctx, u.ID, in, func(identity.User) error { return nil })
	refused(err)
}

// A change of an account whose transaction runs again is recorded once, and the
// API tokens it revoked are counted once.
func TestUserChangeTriedAgain(t *testing.T) {
	bob := func(disabled bool) identity.UserInput {
		return identity.UserInput{Username: "bob", Roles: []rbac.Role{identity.RoleViewer}, Disabled: disabled}
	}
	for _, tc := range []struct {
		// tx is the name of the transaction, action that of the change.
		tx, action string
		// tokens is the count in the record, -1 for none.
		tokens int64
		ends   int32
		act    func(context.Context, *identity.Users, string) error
	}{
		{"sqlusers.create", "create", -1, 0, func(ctx context.Context, u *identity.Users, _ string) error {
			_, err := u.Create(ctx, identity.UserInput{Username: "eve", Disabled: true})
			return err
		}},
		{"sqlusers.update", "update", 2, 1, func(ctx context.Context, u *identity.Users, id string) error {
			_, err := u.Update(ctx, id, bob(true), func(identity.User) error { return nil })
			return err
		}},
		{"sqlusers.reset_two_factor", "reset_two_factor", 2, 0, func(ctx context.Context, u *identity.Users, id string) error {
			return u.ResetTwoFactor(ctx, id)
		}},
		{"sqlusers.delete", "delete", 2, 1, func(ctx context.Context, u *identity.Users, id string) error { return u.Delete(ctx, id) }},
	} {
		t.Run(tc.action, func(t *testing.T) {
			var busy atomic.Bool
			db := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
				if name == tc.tx && busy.CompareAndSwap(true, false) {
					return sqlitetest.Busy()
				}
				return nil
			}))
			users, tokens := newUsers(t, db)
			ctx := store.System(t.Context(), "test")
			u, err := users.Create(ctx, bob(false))
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, _, err := tokens.Issue(ctx, token.IssueInput[webapi.TokenScope]{Name: "one", OwnerID: u.ID}); err != nil {
					t.Fatal(err)
				}
			}
			var made []store.Change
			var ended atomic.Int32
			db.OnRecord(func(_ context.Context, tx *sqlitedb.Tx, c store.Change) error {
				tx.AfterCommit(func() { made = append(made, c) })
				return nil
			})
			users.OnAccountEnd(func(_ context.Context, tx *sqlitedb.Tx, id string, deleted bool) error {
				if id != u.ID || deleted != (tc.action == "delete") {
					t.Errorf("ended %s, deleted %t", id, deleted)
				}
				tx.AfterCommit(func() { ended.Add(1) })
				return nil
			})
			before := entries(t, db, tc.action)

			busy.Store(true)
			if err := tc.act(ctx, users, u.ID); err != nil {
				t.Fatal(err)
			}

			if n := entries(t, db, tc.action) - before; busy.Load() || n != 1 || len(made) != 1 || ended.Load() != tc.ends {
				t.Fatalf("commit not failed %t, %d audit entries, %d changes, ended %d times", busy.Load(), n, len(made), ended.Load())
			}
			revoked, counted := made[0].Details["tokens_revoked"].(int64)
			if made[0].Action != tc.action || counted != (tc.tokens >= 0) || counted && revoked != tc.tokens {
				t.Errorf("recorded %+v", made[0])
			}
		})
	}
}

func entries(t *testing.T, db *store.Store, action string) (n int) {
	t.Helper()
	if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM audit_events WHERE action = ?", "user."+action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
