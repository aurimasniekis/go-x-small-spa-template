package identity_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/auth/webapi/webapitest"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// seeded adds the users of go-x's store tests to the database.
type seeded struct {
	*identity.Store
	t  *testing.T
	db *store.Store
}

func newSeeded(t *testing.T) seeded {
	db := storetest.Open(t)
	return seeded{Store: identity.NewStore(db), t: t, db: db}
}

func (s seeded) Add(u webapi.User) {
	s.t.Helper()
	err := s.db.DB.Tx(s.t.Context(), "test.add_user", func(tx *sqlitedb.Tx) error {
		now := time.Now().UnixMilli()
		_, err := tx.ExecContext(s.t.Context(), `INSERT INTO users (id, username, display_name, password_hash, totp_secret,
			totp_enabled, totp_last_step, disabled_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			u.ID, u.Username, u.DisplayName, u.PasswordHash, u.TOTPSecret, u.TOTPEnabled, u.TOTPLastStep, now, now)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

func TestStore(t *testing.T) {
	webapitest.Run(t, func(t *testing.T) webapitest.Seeder { return newSeeded(t) })
}

// Of two first single sign-ons of one person, only one is a sign-up.
func TestStoreExistingReport(t *testing.T) {
	webapitest.RunExistingReport(t, func(t *testing.T) webapitest.Seeder { return newSeeded(t) })
}

// A transaction that runs again reports an existing account once.
func TestStoreExistingReportOfATransactionThatRunsAgain(t *testing.T) {
	var busy atomic.Bool
	db := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
		if name == "user.create_federated" && busy.CompareAndSwap(true, false) {
			return sqlitetest.Busy()
		}
		return nil
	}))
	s := identity.NewStore(db)
	c := oidc.Claims{Issuer: "https://id.example.com", Subject: "subject", PreferredUsername: "bob"}
	if _, err := s.CreateFederated(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	busy.Store(true)
	reports := 0
	_, err := s.CreateFederated(webapi.ContextWithExistingReport(t.Context(), func() { reports++ }), c)
	if err != nil || busy.Load() || reports != 1 {
		t.Errorf("err %v, commit not failed %t, reports %d, want one", err, busy.Load(), reports)
	}
}

// The check and the write are one transaction: what the check registers to run
// after its commit sees what was written.
func TestStoreChangeCheckSharesTheWrite(t *testing.T) {
	const id = "usr_shares"
	for _, tc := range []struct {
		name  string
		write func(context.Context, seeded) error
		// stored is true once the write is.
		stored string
	}{
		{"password", func(ctx context.Context, s seeded) error {
			_, err := s.ReplacePasswordHash(ctx, id, "old", "new")
			return err
		}, "password_hash = 'new'"},
		{"two-factor", func(ctx context.Context, s seeded) error {
			return s.BeginTOTP(ctx, id, []byte("secret"))
		}, "totp_secret IS NOT NULL"},
		{"recovery codes", func(ctx context.Context, s seeded) error {
			return s.ReplaceRecoveryCodes(ctx, id, [][]byte{[]byte("code")})
		}, "EXISTS (SELECT 1 FROM user_recovery_codes WHERE user_id = users.id)"},
		{"identity", func(ctx context.Context, s seeded) error {
			return s.LinkIdentity(ctx, id, "https://id.example.com", "subject")
		}, "EXISTS (SELECT 1 FROM user_identities WHERE user_id = users.id)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeeded(t)
			s.Add(webapi.User{ID: id, Username: "shares", PasswordHash: "old"})
			seen := false
			ctx := webapi.ContextWithChangeCheck(t.Context(), func(ctx context.Context, q session.Querier, _ webapi.User) error {
				tx, ok := q.(*sqlitedb.Tx)
				if !ok {
					return fmt.Errorf("the check got %T, not the transaction of the write", q)
				}
				tx.AfterCommit(func() {
					err := s.db.Read().QueryRowContext(context.WithoutCancel(ctx), "SELECT "+tc.stored+" FROM users WHERE id = ?", id).Scan(&seen)
					if err != nil {
						t.Error(err)
					}
				})
				return nil
			})
			if err := tc.write(ctx, s); err != nil {
				t.Fatal(err)
			}
			if !seen {
				t.Error("the transaction the check got committed without the write")
			}
		})
	}
}

// The account writes call the check of their request inside their transaction.
func TestStoreChangeCheck(t *testing.T) {
	webapitest.RunChangeCheck(t, func(t *testing.T) webapitest.Seeder { return newSeeded(t) })
}
