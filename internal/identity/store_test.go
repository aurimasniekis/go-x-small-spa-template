package identity_test

import (
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/auth/webapi/webapitest"
	"github.com/aurimasniekis/go-x/sqlitedb"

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
	err := s.db.Tx(s.t.Context(), "test.add_user", func(tx *sqlitedb.Tx) error {
		now := time.Now().UnixMilli()
		_, err := tx.ExecContext(s.t.Context(), `INSERT INTO users (id, username, display_name, password_hash, totp_secret,
			totp_enabled, totp_last_step, disabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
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

// The account writes call the check of their request inside their transaction.
func TestStoreChangeCheck(t *testing.T) {
	webapitest.RunChangeCheck(t, func(t *testing.T) webapitest.Seeder { return newSeeded(t) })
}
