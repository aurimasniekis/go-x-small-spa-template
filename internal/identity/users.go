package identity

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// User is an account as administrators see it.
type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	// Roles are those given to the account itself, not what a group adds.
	Roles            []rbac.Role `json:"roles"`
	Disabled         bool        `json:"disabled"`
	HasPassword      bool        `json:"has_password"`
	TwoFactorEnabled bool        `json:"two_factor_enabled"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

func userOf(a sqlusers.Account) User {
	return User{ID: a.ID, Username: a.Username, DisplayName: a.DisplayName, Roles: a.Roles, Disabled: a.Disabled,
		HasPassword: a.HasPassword, TwoFactorEnabled: a.TwoFactor, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
}

// Users manages accounts with the rules of go-x auth/sqlusers. Added here are
// the confirmation of an operation's caller, entity tags, and errors that name
// the field of the form. Store records the changes. Sign-in itself is go-x
// auth/webapi.
type Users struct {
	store   *Store
	service *sqlusers.Service
	ended   AccountEnded
	turns   accountLocks
}

// AccountEnded stops what goes on in the name of an account, in the transaction
// that disables or deletes it. An error keeps the account as it was.
type AccountEnded func(ctx context.Context, tx *sqlitedb.Tx, id string, deleted bool) error

// OnAccountEnd sets what else happens when an account is disabled or deleted.
// Call it before the server starts.
func (s *Users) OnAccountEnd(f AccountEnded) { s.ended = f }

// NewUsers returns the account service. Whoever holds a role that may manage
// users can use it. Only administrators can change administrators or make
// somebody one.
func NewUsers(st *Store, h *password.Hasher, sm *session.Manager, t *token.Manager[webapi.TokenScope], e *rbac.Engine) (*Users, error) {
	s := &Users{store: st}
	p := sqlusers.Policy{Admin: RoleAdmin, Default: st.jitRole, Domain: Domain}
	for _, r := range roles {
		p.Roles = append(p.Roles, r.ID)
		if r.ID != RoleAdmin && rbac.Covers(e.RolePermissions(r.ID), []rbac.Permission{UsersManage}) {
			p.Managers = append(p.Managers, r.ID)
		}
	}
	var err error
	s.service, err = sqlusers.NewService(st.Store, p, sqlusers.WithHasher(h), sqlusers.WithRBAC(e),
		sqlusers.WithSessions(sm), sqlusers.WithTokens(t), sqlusers.WithRevoke(s.end), sqlusers.WithConfirm(s.confirm))
	return s, err
}

// end is called whenever the access of an account ends, also by a new password
// or a two-factor reset, which leave alone what goes on in its name.
func (s *Users) end(ctx context.Context, tx *sqlitedb.Tx, id, reason string) error {
	deleted := reason == "account_deleted"
	if s.ended == nil || !deleted && reason != "account_disabled" {
		return nil
	}
	return s.ended(ctx, tx, id, deleted)
}

// listPage is the largest page go-x reads.
const listPage = 1000

// List returns every user, by name.
func (s *Users) List(ctx context.Context) ([]User, error) {
	out := []User{}
	for after := ""; ; {
		page, err := s.service.List(ctx, sqlusers.Filter{After: after, Limit: listPage})
		if err != nil {
			return nil, err
		}
		for _, a := range page {
			out = append(out, userOf(a))
			after = a.Username
		}
		if len(page) < listPage {
			return out, nil
		}
	}
}

// Get returns one user.
func (s *Users) Get(ctx context.Context, id string) (User, error) {
	a, err := s.service.Get(ctx, id)
	return userOf(a), explain(err, UserInput{})
}

// Any reports whether an account exists.
func (s *Users) Any(ctx context.Context) (bool, error) { return s.service.HasUsers(ctx) }

// RolesNow returns the roles an account holds as they are stored, those of its
// groups too: none while it is disabled, or when it does not exist. An open
// change stream follows them by the "user" entries of the change feed, so
// whatever changes the roles or the state of an existing account records one in
// the same transaction.
func (s *Users) RolesNow(ctx context.Context, id string) ([]rbac.Role, error) {
	held, _, err := granted(s.service.Get(ctx, id))
	return held, err
}

// RolesTx is RolesNow as tx reads them. It also returns whether the account
// exists and is enabled.
func (s *Users) RolesTx(ctx context.Context, tx *sqlitedb.Tx, id string) (held []rbac.Role, enabled bool, err error) {
	return granted(s.service.GetTx(ctx, tx, id))
}

func granted(a sqlusers.Account, err error) ([]rbac.Role, bool, error) {
	if errors.Is(err, sqlusers.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil || a.Disabled {
		return nil, false, err
	}
	return a.EffectiveRoles, true, nil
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

// ErrSetUp is returned by CreateFirst when an account exists.
var ErrSetUp = apperr.New(apperr.CodeNotFound, "the server is already set up")

// Create adds an account. One that is disabled can never sign in before it is
// enabled.
func (s *Users) Create(ctx context.Context, in UserInput) (User, error) {
	var made sqlusers.Account
	err := s.write(ctx, sqlusers.OpCreate, in, nil, func(ctx context.Context) (err error) {
		made, err = s.service.Create(ctx, sqlusers.NewAccount{Username: in.Username, DisplayName: in.DisplayName,
			Roles: in.Roles, Password: in.Password, Disabled: in.Disabled})
		return err
	})
	return userOf(made), err
}

// CreateFirst adds the first administrator, or fails with ErrSetUp when any
// account exists. The check and the insert are one write transaction, so of
// two callers only one succeeds.
func (s *Users) CreateFirst(ctx context.Context, in UserInput) (User, error) {
	var made sqlusers.Account
	// The check of go-x is enough: whoever asks, no account may exist.
	err := s.write(store.Unconfirmed(ctx), sqlusers.OpCreateFirst, in, nil, func(ctx context.Context) (err error) {
		made, err = s.service.CreateFirst(ctx, sqlusers.NewAccount{Username: in.Username, DisplayName: in.DisplayName, Password: in.Password})
		return err
	})
	return userOf(made), err
}

// Update replaces what an administrator controls on an account. match gets the
// account as the transaction of the change reads it, and refuses a change that
// is based on another state. A new password or disabling the account ends its
// sessions and revokes its API tokens. Enabling it revokes the tokens it still
// holds. An update that changes nothing is not recorded.
func (s *Users) Update(ctx context.Context, id string, in UserInput, match func(User) error) (User, error) {
	var saved sqlusers.Account
	err := s.write(ctx, sqlusers.OpUpdate, in, match, func(ctx context.Context) error {
		return s.withVersion(ctx, id, func(cur sqlusers.Account) (err error) {
			name := in.Username
			if fold(name) == cur.Username {
				// A name that is kept does not have to be valid for a new account.
				name = cur.Username
			}
			change := sqlusers.Change{Username: &name, DisplayName: &in.DisplayName, Roles: &in.Roles, Disabled: &in.Disabled}
			if in.Password != "" {
				change.Password, change.EndAccess = &in.Password, true
			}
			saved, err = s.service.Update(ctx, id, change, cur.Version)
			return err
		})
	})
	return userOf(saved), err
}

// ResetTwoFactor turns a user's second factor off, for a lost device, and ends
// their sessions and API tokens, so that whoever else acts as them does not
// stay.
func (s *Users) ResetTwoFactor(ctx context.Context, id string) error {
	return s.write(ctx, sqlusers.OpResetTwoFactor, UserInput{}, nil, func(ctx context.Context) error {
		_, err := s.service.ResetTwoFactor(ctx, id, sqlusers.WithEndAccess())
		return err
	})
}

// Delete removes an account, its sessions and its API tokens.
func (s *Users) Delete(ctx context.Context, id string) error {
	return s.write(ctx, sqlusers.OpDelete, UserInput{}, nil, func(ctx context.Context) error {
		return s.withVersion(ctx, id, func(cur sqlusers.Account) error { return s.service.Delete(ctx, id, cur.Version) })
	})
}

// attempt is one call of write, for confirm.
type attempt struct {
	match func(User) error
	// confirmed is set when the caller may make the change.
	confirmed bool
}

type attemptKey struct{}

// write calls do, which makes one change through the service, and turns its
// errors into those of the server. A refusal of the caller is recorded.
func (s *Users) write(ctx context.Context, op sqlusers.Op, in UserInput, match func(User) error, do func(context.Context) error) error {
	a := &attempt{match: match}
	// go-x looks at the roles of the caller, not at what an API token is limited
	// to, so the permission is asked for here, whatever the operation requires.
	ctx = context.WithValue(store.Require(ctx, UsersManage), attemptKey{}, a)
	err := do(ctx)
	switch {
	case errors.Is(err, webapi.ErrSessionEnded):
		err = store.ErrAccessEnded
	case errors.Is(err, sqlusers.ErrNotAdmin) && !a.confirmed:
		// Refused before the transaction, to spare the hash of a password. Ask
		// again for the reason, which the answer and the audit log give.
		if why := s.store.db.ReadTx(ctx, action(op), func(tx *sqlitedb.Tx) error { return s.ask(ctx, tx, op) }); why != nil {
			err = why
		}
	}
	s.store.db.Refused(ctx, action(op), err)
	return explain(err, in)
}

// action is the name of a change in the audit log, such as user.create.
func action(op sqlusers.Op) string { return "user." + string(op) }

// ask confirms the caller of ctx in tx.
func (s *Users) ask(ctx context.Context, tx *sqlitedb.Tx, op sqlusers.Op) error {
	check, err := s.store.db.Confirmation(ctx, action(op))
	if err != nil || check == nil {
		return err
	}
	return check(ctx, tx)
}

// confirm comes first in the transaction of every change.
func (s *Users) confirm(ctx context.Context, tx *sqlitedb.Tx, w sqlusers.Write) error {
	if err := s.ask(ctx, tx, w.Op); err != nil {
		return err
	}
	a, ok := ctx.Value(attemptKey{}).(*attempt)
	if !ok {
		return nil
	}
	a.confirmed = true
	if a.match == nil {
		return nil
	}
	cur, err := s.service.GetTx(ctx, tx, w.TargetID)
	if err != nil {
		return err
	}
	return a.match(userOf(cur))
}

// versionTries is how often withVersion starts again. Only changes made
// elsewhere get in between, such as users changing their own password, so it is
// not reached.
const versionTries = 100

// withVersion calls change with the account as it is now. go-x takes a change
// only with the current version. Whether the caller has seen that version is for
// match to say, in the transaction, so one that rose since is read again.
//
// The changes made here take turns by account: saves at the same time would
// otherwise pass each other again and again, hashing the password every time.
// Never call it inside a write transaction, which the holder of a turn may be
// waiting for.
func (s *Users) withVersion(ctx context.Context, id string, change func(sqlusers.Account) error) error {
	unlock, err := s.turns.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	for try := 1; ; try++ {
		cur, err := s.service.Get(ctx, id)
		// That there is no such account is said by the change, once it has
		// confirmed the caller.
		if err != nil && !errors.Is(err, sqlusers.ErrNotFound) {
			return err
		}
		if err = change(cur); try == versionTries || !errors.Is(err, sqlusers.ErrVersion) {
			return err
		}
	}
}

// fold returns the form in which usernames are stored.
func fold(username string) string { return strings.ToLower(strings.TrimSpace(username)) }

// explain returns the errors of go-x that a person can do something about in the
// words of the interface, and names the field of in that is wrong.
func explain(err error, in UserInput) error {
	var v apperr.Validation
	var short *password.TooShortError
	var long *password.TooLongError
	switch {
	case errors.Is(err, sqlusers.ErrInvalidUsername):
		v.Add("username", "must be 2 to 64 characters of a-z, 0-9, dot, dash and underscore")
	case errors.Is(err, sqlusers.ErrInvalidDisplayName):
		v.Add("display_name", "must be at most 200 characters")
	case errors.Is(err, sqlusers.ErrUnknownRole):
		for _, r := range in.Roles {
			v.Check(ValidRole(r), "roles", "unknown role %q", r)
		}
	case errors.As(err, &short):
		v.Add("password", "%s", short.Error())
	case errors.As(err, &long):
		v.Add("password", "%s", long.Error())
	case errors.Is(err, password.ErrInvalidCharacters):
		v.Add("password", "has a character that cannot be used in a password")
	case errors.Is(err, sqlusers.ErrPasswordRequired):
		v.Add("password", "must not be empty")
	case errors.Is(err, sqlusers.ErrUsernameTaken):
		return apperr.Wrap(apperr.CodeAlreadyExists, err, "a user named %q exists", fold(in.Username))
	case errors.Is(err, sqlusers.ErrNotFound):
		return apperr.Wrap(apperr.CodeNotFound, err, "no such user")
	case errors.Is(err, sqlusers.ErrOwnRole):
		return apperr.Wrap(apperr.CodeForbidden, err, "you cannot change your own roles; ask another administrator to do it")
	case errors.Is(err, sqlusers.ErrLastAdmin):
		return apperr.Wrap(apperr.CodeConflict, err, "this is the last administrator who can sign in; make another user an administrator first")
	case errors.Is(err, sqlusers.ErrVersion):
		return apperr.Wrap(apperr.CodeConflict, err, "the user is being changed by others; try again")
	case errors.Is(err, sqlusers.ErrUsersExist):
		return ErrSetUp
	default:
		return err
	}
	return v.Err()
}
