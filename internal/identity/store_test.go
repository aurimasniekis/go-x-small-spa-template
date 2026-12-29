package identity_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/token"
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
	return seededOn(t, storetest.Open(t))
}

func seededOn(t *testing.T, db *store.Store) seeded {
	return seeded{Store: identity.NewStore(db, identity.RoleViewer), t: t, db: db}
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

func TestStoreIdentities(t *testing.T) {
	webapitest.RunIdentities(t, func(t *testing.T) webapitest.IdentitySeeder { return newSeeded(t) })
}

// A transaction that runs again reports an existing account once.
func TestStoreExistingReportOfATransactionThatRunsAgain(t *testing.T) {
	var busy atomic.Bool
	db := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
		if name == "sqlusers.create_federated" && busy.CompareAndSwap(true, false) {
			return sqlitetest.Busy()
		}
		return nil
	}))
	s := seededOn(t, db)
	// No single sign-on account is made before there is any account.
	s.Add(webapi.User{ID: "usr_first", Username: "alice"})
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

// Every change that signing in or a user's own account makes is recorded once,
// also when its transaction runs again.
func TestStoreRecordsOnceWhenTriedAgain(t *testing.T) {
	const id, issuer = "usr_once", "https://id.example.com"
	secret, codes := []byte("secret"), [][]byte{[]byte("code")}
	enroll := func(ctx context.Context, s seeded) error { return s.BeginTOTP(ctx, id, secret) }
	enable := func(ctx context.Context, s seeded) error {
		if err := enroll(ctx, s); err != nil {
			return err
		}
		_, err := s.EnableTOTP(ctx, id, secret, 1, codes)
		return err
	}
	link := func(ctx context.Context, s seeded) error { return s.LinkIdentity(ctx, id, issuer, "subject") }
	issue := func(ctx context.Context, s seeded) error {
		return identity.NewTokens(s.Store).Insert(ctx, token.Record[webapi.TokenScope]{ID: "tok_once", OwnerID: id, CreatedAt: time.Now()}, []byte("digest"))
	}
	for _, tc := range []struct {
		// tx is the name of the transaction of the write.
		tx           string
		setup, write func(context.Context, seeded) error
	}{
		{"sqlusers.replace_password_hash", nil, func(ctx context.Context, s seeded) error {
			_, err := s.ReplacePasswordHash(ctx, id, "old", "new")
			return err
		}},
		{"sqlusers.begin_totp", nil, enroll},
		{"sqlusers.enable_totp", enroll, func(ctx context.Context, s seeded) error {
			_, err := s.EnableTOTP(ctx, id, secret, 1, codes)
			return err
		}},
		{"sqlusers.disable_totp", enable, func(ctx context.Context, s seeded) error { return s.DisableTOTP(ctx, id) }},
		{"sqlusers.replace_recovery_codes", enable, func(ctx context.Context, s seeded) error {
			return s.ReplaceRecoveryCodes(ctx, id, [][]byte{[]byte("new")})
		}},
		{"sqlusers.use_recovery_code", enable, func(ctx context.Context, s seeded) error {
			unused, err := s.UnusedRecoveryCodes(ctx, id)
			if err != nil || len(unused) != 1 {
				return fmt.Errorf("unused codes %d: %w", len(unused), err)
			}
			_, err = s.UseRecoveryCode(ctx, id, unused[0].ID, unused[0].Digest)
			return err
		}},
		{"sqlusers.link_identity", nil, link},
		{"sqlusers.unlink_identity", link, func(ctx context.Context, s seeded) error { return s.UnlinkIdentity(ctx, id, issuer, "subject") }},
		{"sqlusers.create_federated", nil, func(ctx context.Context, s seeded) error {
			_, err := s.CreateFederated(ctx, oidc.Claims{Issuer: issuer, Subject: "new", PreferredUsername: "bob"})
			return err
		}},
		{"token.revoke", issue, func(ctx context.Context, s seeded) error {
			return identity.NewTokens(s.Store).Revoke(ctx, "tok_once", time.Now())
		}},
	} {
		t.Run(tc.tx, func(t *testing.T) {
			var busy atomic.Bool
			db := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
				if name == tc.tx && busy.CompareAndSwap(true, false) {
					return sqlitetest.Busy()
				}
				return nil
			}))
			s := seededOn(t, db)
			s.Add(webapi.User{ID: id, Username: "once", PasswordHash: "old"})
			if tc.setup != nil {
				if err := tc.setup(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			}
			ctx := webapi.ContextWithChangeRecord(t.Context(), func(ctx context.Context, q session.TxQuerier, _ webapi.Stored) error {
				return db.Audit.RecordTx(ctx, q, audit.Event{Action: "test.change"})
			})
			busy.Store(true)
			if err := tc.write(ctx, s); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM audit_events WHERE action = 'test.change'").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if busy.Load() || n != 1 {
				t.Errorf("commit not failed %t, %d entries, want one", busy.Load(), n)
			}
		})
	}
}

// An account that is disabled does not exist for signing in.
func TestStoreDisabledAccount(t *testing.T) {
	const id, issuer = "usr_off", "https://id.example.com"
	s := newSeeded(t)
	s.Add(webapi.User{ID: id, Username: "off", PasswordHash: "old"})
	ctx := t.Context()
	if err := s.LinkIdentity(ctx, id, issuer, "subject"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.DB.Tx(ctx, "test.disable", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE users SET disabled_at = 1 WHERE id = ?", id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for name, sign := range map[string]func() error{
		"by name":     func() error { _, err := s.UserByUsername(ctx, "off"); return err },
		"by ID":       func() error { _, err := s.UserByID(ctx, id); return err },
		"by identity": func() error { _, err := s.UserByIdentity(ctx, issuer, "subject"); return err },
		"link":        func() error { return s.LinkIdentity(ctx, id, issuer, "other") },
		"two-factor":  func() error { return s.BeginTOTP(ctx, id, []byte("secret")) },
	} {
		if err := sign(); !errors.Is(err, webapi.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := s.CreateFederated(ctx, oidc.Claims{Issuer: issuer, Subject: "subject"})
	if !errors.Is(err, webapi.ErrNotAllowed) {
		t.Errorf("single sign-on: %v", err)
	}
}
