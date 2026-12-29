package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Tokens keeps API tokens. When a signed-in user creates or revokes one of
// their own, it confirms the session and the account in the transaction that
// writes, and stores the audit event of a revocation there, as Store does for
// changes of the account.
type Tokens struct {
	sqlstore.TokenStore[webapi.TokenScope]
	users *Store
}

// NewTokens returns the token store in the database of users.
func NewTokens(users *Store) Tokens {
	return Tokens{TokenStore: sqlstore.Tokens[webapi.TokenScope](users.db.DB), users: users}
}

// Insert implements token.Store.
func (t Tokens) Insert(ctx context.Context, r token.Record[webapi.TokenScope], digest []byte) error {
	// The sign-in API records a new token itself, before the client gets it.
	return t.change(ctx, "token.insert", r.OwnerID, func(tx *sqlitedb.Tx) (bool, error) {
		return false, t.InsertTx(ctx, tx, r, digest)
	})
}

// Revoke implements token.Store.
func (t Tokens) Revoke(ctx context.Context, id string, at time.Time) error {
	_, err := t.RevokeReport(ctx, id, at)
	return err
}

// RevokeReport implements token.RevokeReporter. Without it the one of the
// embedded store would revoke without confirming anybody.
func (t Tokens) RevokeReport(ctx context.Context, id string, at time.Time) (bool, error) {
	// The owner of a token never changes, so it can be read before.
	r, err := t.Get(ctx, id)
	if err != nil {
		return false, err
	}
	var revoked bool
	err = t.change(ctx, "token.revoke", r.OwnerID, func(tx *sqlitedb.Tx) (bool, error) {
		var err error
		revoked, err = t.RevokeReportTx(ctx, tx, id, at)
		return revoked, err
	})
	return revoked && err == nil, err
}

// change is the write transaction of a change of userID's tokens. The sign-in
// API puts a check in the context of a request's change: it is called first,
// with the account as the transaction reads it, so that the session and the
// account still hold when fn writes. fn reports whether it changed something,
// which is then recorded in the same transaction.
func (t Tokens) change(ctx context.Context, name, userID string, fn func(*sqlitedb.Tx) (bool, error)) error {
	return t.users.db.Tx(store.Unconfirmed(ctx), name, func(tx *sqlitedb.Tx) error {
		if check, ok := webapi.ChangeCheckFrom(ctx); ok {
			now, err := signInUser(ctx, tx, userID)
			if err != nil {
				return err
			}
			if err := check(ctx, tx, now); err != nil {
				return fmt.Errorf("change tokens: %w", err)
			}
		}
		changed, err := fn(tx)
		if err != nil || !changed {
			return err
		}
		if rec, ok := webapi.ChangeRecordFrom(ctx); ok {
			if err := rec(ctx, tx, webapi.Stored{}); err != nil {
				return fmt.Errorf("record change: %w", err)
			}
		}
		return nil
	})
}

// signInUser reads an account in tx, as the check of a change wants it. A
// missing or disabled account is the zero user.
func signInUser(ctx context.Context, tx *sqlitedb.Tx, id string) (webapi.User, error) {
	var u webapi.User
	err := tx.QueryRowContext(ctx, `SELECT id, username, display_name, password_hash, totp_secret, totp_enabled, totp_last_step
		FROM users WHERE disabled_at = 0 AND id = ?`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.TOTPSecret, &u.TOTPEnabled, &u.TOTPLastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return webapi.User{}, nil
	}
	return u, err
}
