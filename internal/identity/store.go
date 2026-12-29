package identity

import (
	"context"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Store is the accounts as signing in and a user's own account reach them:
// go-x auth/sqlusers on the tables of the server. A disabled user is invisible
// to it, so sessions and API tokens of that user stop working at once.
//
// Its writes confirm no operation's caller: the sign-in API says who may ask
// for them. It puts a check and a record in the context of a change that a
// signed-in user asks for, and each write calls them in its own transaction,
// so that the change and its audit entry are one.
type Store struct {
	*sqlusers.Store
	db      *store.Store
	jitRole rbac.Role
}

// NewStore returns the user store kept in db. jitRole is the role of accounts
// created by a first SSO sign-in, empty for none. It must not be a role that
// may manage users: see MayManageUsers.
func NewStore(db *store.Store, jitRole rbac.Role) *Store {
	st := &Store{db: db, jitRole: jitRole}
	st.Store = sqlusers.New(db.DB,
		store.AccountTables(),
		sqlusers.WithDomain(Domain),
		sqlusers.WithDefaultRole(jitRole),
		sqlusers.WithRecord(st.record),
	)
	return st
}

// record records a change that Users made, in its transaction. go-x calls it
// for every write of an account. Those of signing in and of a user's own
// account have an audit entry of the sign-in API already.
func (st *Store) record(ctx context.Context, tx *sqlitedb.Tx, c sqlusers.Recorded) error {
	// An account created with an identity is a first single sign-on.
	if c.Account == nil || c.Identity != nil {
		return nil
	}
	u, details := userOf(*c.Account), map[string]any{}
	var name string
	switch c.Action {
	case sqlusers.ActionAccountCreated:
		name, details["roles"] = "create", u.Roles
	case sqlusers.ActionAccountUpdated, sqlusers.ActionAccountDisabled, sqlusers.ActionAccountEnabled:
		name, details["roles"], details["disabled"], details["password_changed"] = "update", u.Roles, u.Disabled, c.PasswordChanged
	case sqlusers.ActionAccountDeleted:
		name = "delete"
	case sqlusers.ActionTwoFactorReset, sqlusers.ActionAccessEnded:
		name = "reset_two_factor"
	default:
		return nil
	}
	if c.AccessEnded {
		details["tokens_revoked"] = c.RevokedTokens
		// Enabling revokes what is left, but there was no access to end.
		if c.Action != sqlusers.ActionAccountEnabled || c.PasswordChanged {
			details["access_ended"] = true
		}
	}
	return st.db.Record(ctx, tx, store.Change{Kind: "user", Action: name, ID: u.ID, Name: u.Username, Details: details,
		Event: map[string]any{"id": u.ID, "username": u.Username, "roles": u.Roles, "disabled": u.Disabled}})
}

var (
	_ webapi.UserStore      = (*Store)(nil)
	_ webapi.IdentityLinker = (*Store)(nil)
	_ rbac.GrantLoader      = (*Store)(nil)
)
