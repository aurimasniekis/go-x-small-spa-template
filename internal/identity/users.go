package identity

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// User is an account as administrators see it.
type User struct {
	ID               string      `json:"id"`
	Username         string      `json:"username"`
	DisplayName      string      `json:"display_name"`
	Roles            []rbac.Role `json:"roles"`
	Disabled         bool        `json:"disabled"`
	HasPassword      bool        `json:"has_password"`
	TwoFactorEnabled bool        `json:"two_factor_enabled"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// NormalizeUsername returns the stored form of a username.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidUsername checks a normalized username.
func ValidUsername(s string) error {
	if !usernameRE.MatchString(s) {
		return errors.New("must be 1 to 64 characters of a-z, 0-9, dot, dash and underscore, starting with a letter or digit")
	}
	return nil
}

// Users manages accounts. Sign-in itself is go-x auth/webapi.
type Users struct {
	store    *Store
	hasher   *password.Hasher
	sessions *session.Manager
	tokens   *token.Manager[webapi.TokenScope]
	engine   *rbac.Engine
	ended    AccountEnded
}

// AccountEnded stops what goes on in the name of an account, in the transaction
// that disables or deletes it. An error keeps the account as it was.
type AccountEnded func(ctx context.Context, tx *sqlitedb.Tx, id string, deleted bool) error

// OnAccountEnd sets what else happens when an account is disabled or deleted.
// Call it before the server starts.
func (s *Users) OnAccountEnd(f AccountEnded) { s.ended = f }

// NewUsers returns the account service.
func NewUsers(st *Store, h *password.Hasher, s *session.Manager, t *token.Manager[webapi.TokenScope], e *rbac.Engine) *Users {
	return &Users{store: st, hasher: h, sessions: s, tokens: t, engine: e}
}

const userColumns = `u.id, u.username, u.display_name, u.disabled_at <> 0, u.password_hash <> '', u.totp_enabled, u.created_at, u.updated_at,
	coalesce((SELECT group_concat(role, ',' ORDER BY role) FROM user_roles WHERE user_id = u.id), '')`

func scanUser(scan func(...any) error) (User, error) {
	var u User
	var roles string
	var created, updated int64
	if err := scan(&u.ID, &u.Username, &u.DisplayName, &u.Disabled, &u.HasPassword, &u.TwoFactorEnabled, &created, &updated, &roles); err != nil {
		return u, err
	}
	u.CreatedAt, u.UpdatedAt, u.Roles = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated), []rbac.Role{}
	for _, r := range strings.FieldsFunc(roles, func(r rune) bool { return r == ',' }) {
		u.Roles = append(u.Roles, rbac.Role(r))
	}
	return u, nil
}

// List returns every user, by name.
func (s *Users) List(ctx context.Context) ([]User, error) {
	rows, err := s.store.db.Read().QueryContext(ctx, `SELECT `+userColumns+` FROM users u ORDER BY u.username`)
	return store.Collect(rows, err, func(r *sql.Rows) (User, error) { return scanUser(r.Scan) })
}

// Get returns one user.
func (s *Users) Get(ctx context.Context, id string) (User, error) {
	return getUser(ctx, s.store.db.Read(), id)
}

// RolesNow returns the roles an account holds as they are stored: none while it
// is disabled, or when it does not exist. An open change stream follows them by
// the "user" entries of the change feed, so whatever changes the roles or the
// state of an existing account records one in the same transaction.
func (s *Users) RolesNow(ctx context.Context, id string) ([]rbac.Role, error) {
	rows, err := s.store.db.Read().QueryContext(ctx, `SELECT r.role FROM user_roles r JOIN users u ON u.id = r.user_id
		WHERE u.id = ? AND u.disabled_at = 0`, id)
	return store.Collect(rows, err, func(r *sql.Rows) (role rbac.Role, err error) {
		err = r.Scan(&role)
		return role, err
	})
}

// RolesTx returns the roles an account holds as tx reads them, and whether it
// exists and is enabled.
func RolesTx(ctx context.Context, tx *sqlitedb.Tx, id string) (roles []rbac.Role, enabled bool, err error) {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ? AND disabled_at = 0`, id).Scan(&n); err != nil || n == 0 {
		return nil, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT role FROM user_roles WHERE user_id = ?`, id)
	roles, err = store.Collect(rows, err, func(r *sql.Rows) (role rbac.Role, err error) {
		err = r.Scan(&role)
		return role, err
	})
	return roles, true, err
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getUser(ctx context.Context, q querier, id string) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return u, apperr.New(apperr.CodeNotFound, "no such user")
	}
	return u, err
}

// Any reports whether an account exists.
func (s *Users) Any(ctx context.Context) (bool, error) {
	return anyUser(ctx, s.store.db.Read())
}

func anyUser(ctx context.Context, q querier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM users LIMIT 1)`).Scan(&n)
	return n > 0, err
}

// UserInput is what an administrator sets on an account.
type UserInput struct {
	Username    string
	DisplayName string
	Roles       []rbac.Role
	Disabled    bool
	// Password is set when not empty. Accounts without one sign in with SSO.
	Password string
}

func (s *Users) check(ctx context.Context, in *UserInput) (hash string, err error) {
	var v apperr.Validation
	in.Username, in.DisplayName = NormalizeUsername(in.Username), strings.TrimSpace(in.DisplayName)
	if err := ValidUsername(in.Username); err != nil {
		v.Add("username", "%s", err.Error())
	}
	v.Check(len(in.DisplayName) <= 200, "display_name", "must be at most 200 bytes")
	slices.Sort(in.Roles)
	in.Roles = slices.Compact(in.Roles)
	for _, r := range in.Roles {
		v.Check(ValidRole(r), "roles", "unknown role %q", r)
	}
	if in.Password != "" {
		var short *password.TooShortError
		var long *password.TooLongError
		switch hash, err = s.hasher.Hash(ctx, in.Password); {
		case errors.As(err, &short), errors.As(err, &long):
			v.Add("password", "%s", err.Error())
		case err != nil:
			return "", err
		}
	}
	return hash, v.Err()
}

func insertUser(ctx context.Context, tx *sqlitedb.Tx, u *User, hash string) error {
	id, err := ulid.NewPrefixed("usr")
	if err != nil {
		return err
	}
	now := tx.NowMillis()
	u.ID = id
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, password_hash, disabled_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, iif(?, ?, 0), ?, ?)`, id, u.Username, u.DisplayName, hash, u.Disabled, now, now, now); err != nil {
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "a user named %q exists", u.Username)
		}
		return err
	}
	return setRoles(ctx, tx, id, u.Roles)
}

func setRoles(ctx context.Context, tx *sqlitedb.Tx, id string, roles []rbac.Role) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_roles WHERE user_id = ?`, id); err != nil {
		return err
	}
	for _, r := range roles {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_roles (user_id, role) VALUES (?, ?)`, id, string(r)); err != nil {
			return err
		}
	}
	return nil
}

// keepAdmin fails when no enabled administrator would be left.
func keepAdmin(ctx context.Context, tx *sqlitedb.Tx) error {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users u JOIN user_roles r ON r.user_id = u.id
		WHERE u.disabled_at = 0 AND r.role = ?`, string(RoleAdmin)).Scan(&n)
	if err == nil && n == 0 {
		return apperr.New(apperr.CodeConflict, "this is the last enabled administrator")
	}
	return err
}

func (s *Users) record(ctx context.Context, tx *sqlitedb.Tx, action string, u User, details map[string]any) error {
	return s.store.db.Record(ctx, tx, store.Change{Kind: "user", Action: action, ID: u.ID, Name: u.Username, Details: details,
		Event: map[string]any{"id": u.ID, "username": u.Username, "roles": u.Roles, "disabled": u.Disabled}})
}

// reload puts the stored roles in force for requests, once a change to them is
// committed: a caller that has hung up by then must not leave the old ones.
func (s *Users) reload(ctx context.Context) error {
	return s.engine.Reload(context.WithoutCancel(ctx))
}

// ErrSetUp is returned by CreateFirst when an account exists.
var ErrSetUp = apperr.New(apperr.CodeNotFound, "the server is already set up")

// Create adds an account.
func (s *Users) Create(ctx context.Context, in UserInput) (User, error) {
	return s.create(ctx, in, nil)
}

// CreateFirst adds the first administrator, or fails with ErrSetUp when any
// account exists. The check and the insert are one write transaction, so of
// two callers only one succeeds.
func (s *Users) CreateFirst(ctx context.Context, in UserInput) (User, error) {
	if in.Password == "" {
		var v apperr.Validation
		v.Add("password", "must not be empty")
		return User{}, v.Err()
	}
	in.Roles, in.Disabled = []rbac.Role{RoleAdmin}, false
	// The check below is its own: whoever asks, no account may exist.
	return s.create(store.Unconfirmed(ctx), in, func(tx *sqlitedb.Tx) error {
		any, err := anyUser(ctx, tx)
		if err == nil && any {
			return ErrSetUp
		}
		return err
	})
}

func (s *Users) create(ctx context.Context, in UserInput, allowed func(*sqlitedb.Tx) error) (User, error) {
	hash, err := s.check(ctx, &in)
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.store.db.Tx(ctx, "user.create", func(tx *sqlitedb.Tx) error {
		if allowed != nil {
			if err := allowed(tx); err != nil {
				return err
			}
		}
		n := User{Username: in.Username, DisplayName: in.DisplayName, Roles: in.Roles, Disabled: in.Disabled}
		if err := insertUser(ctx, tx, &n, hash); err != nil {
			return err
		}
		if u, err = getUser(ctx, tx, n.ID); err != nil {
			return err
		}
		return s.record(ctx, tx, "create", u, map[string]any{"roles": u.Roles})
	})
	if err != nil {
		return User{}, err
	}
	return u, s.reload(ctx)
}

// Update replaces what an administrator controls on an account. A new
// password or disabling the account ends its sessions and revokes its API
// tokens. Enabling it revokes the tokens it still holds.
func (s *Users) Update(ctx context.Context, id string, in UserInput, match func(User) error) (User, error) {
	hash, err := s.check(ctx, &in)
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.store.db.Tx(ctx, "user.update", func(tx *sqlitedb.Tx) error {
		cur, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := match(cur); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET username = ?1, display_name = ?2, updated_at = ?4, version = version + 1,
			disabled_at = CASE WHEN NOT ?3 THEN 0 WHEN disabled_at = 0 THEN ?4 ELSE disabled_at END,
			password_hash = CASE WHEN ?5 <> '' THEN ?5 ELSE password_hash END WHERE id = ?6`,
			in.Username, in.DisplayName, in.Disabled, tx.NowMillis(), hash, id); err != nil {
			if sqlitedb.IsConstraint(err) {
				return apperr.New(apperr.CodeAlreadyExists, "a user named %q exists", in.Username)
			}
			return err
		}
		if err := setRoles(ctx, tx, id, in.Roles); err != nil {
			return err
		}
		if err := keepAdmin(ctx, tx); err != nil {
			return err
		}
		if hash != "" || in.Disabled {
			if _, err := s.sessions.RevokeUserTx(ctx, tx, id, "", "changed by an administrator"); err != nil {
				return err
			}
		}
		// Only when it becomes disabled, as for its tokens below: what a person
		// turned on again since is not turned off by another change.
		if in.Disabled && !cur.Disabled && s.ended != nil {
			if err := s.ended(ctx, tx, id, false); err != nil {
				return err
			}
		}
		if u, err = getUser(ctx, tx, id); err != nil {
			return err
		}
		details := map[string]any{"roles": u.Roles, "disabled": u.Disabled, "password_changed": hash != ""}
		switch {
		// Only when the account becomes disabled: a later change of a disabled
		// account is not another end of its access.
		case hash != "" || in.Disabled && !cur.Disabled:
			if err := s.endTokens(ctx, tx, id, details); err != nil {
				return err
			}
		// A disabled account can still hold tokens that nothing revoked. They
		// must not start to work again.
		case cur.Disabled && !in.Disabled:
			n, err := s.tokens.RevokeOwnerTx(ctx, tx, id)
			if err != nil {
				return err
			}
			details["tokens_revoked"] = n
		}
		return s.record(ctx, tx, "update", u, details)
	})
	if err != nil {
		return User{}, err
	}
	return u, s.reload(ctx)
}

// endTokens revokes the account's API tokens, which nothing undoes, in the
// transaction of the change that ends its access, and says so in the details of
// the audit entry.
func (s *Users) endTokens(ctx context.Context, tx *sqlitedb.Tx, id string, details map[string]any) error {
	n, err := s.tokens.RevokeOwnerTx(ctx, tx, id)
	details["access_ended"], details["tokens_revoked"] = true, n
	return err
}

// ResetTwoFactor turns a user's second factor off, for a lost device, and ends
// their sessions and API tokens, so that whoever else acts as them does not
// stay.
func (s *Users) ResetTwoFactor(ctx context.Context, id string) error {
	// One transaction, as a password reset is: no reset is kept when the
	// sessions or tokens cannot be ended. webapi.UserStore allows that because
	// they are in the same database and SQLite's writers take turns.
	return s.store.db.Tx(ctx, "user.reset_two_factor", func(tx *sqlitedb.Tx) error {
		u, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET totp_enabled = 0, totp_secret = NULL, totp_last_step = 0,
			version = version + 1 WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_recovery_codes WHERE user_id = ?`, id); err != nil {
			return err
		}
		if _, err := s.sessions.RevokeUserTx(ctx, tx, id, "", "changed by an administrator"); err != nil {
			return err
		}
		details := map[string]any{}
		if err := s.endTokens(ctx, tx, id, details); err != nil {
			return err
		}
		return s.record(ctx, tx, "reset_two_factor", u, details)
	})
}

// Delete removes an account, its sessions and its API tokens.
func (s *Users) Delete(ctx context.Context, id string) error {
	err := s.store.db.Tx(ctx, "user.delete", func(tx *sqlitedb.Tx) error {
		u, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := s.sessions.RevokeUserTx(ctx, tx, id, "", "account deleted"); err != nil {
			return err
		}
		details := map[string]any{}
		if err := s.endTokens(ctx, tx, id, details); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		if err := keepAdmin(ctx, tx); err != nil {
			return err
		}
		// Before the event of the deletion, so that they do not get it.
		if s.ended != nil {
			if err := s.ended(ctx, tx, id, true); err != nil {
				return err
			}
		}
		return s.record(ctx, tx, "delete", u, details)
	})
	if err != nil {
		return err
	}
	return s.reload(ctx)
}
