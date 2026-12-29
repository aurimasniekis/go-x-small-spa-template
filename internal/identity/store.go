package identity

import (
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/auth/webapi"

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
	db *store.Store
}

// NewStore returns the user store kept in db. jitRole is the role of accounts
// created by a first SSO sign-in, empty for none. It must not be a role that
// may manage users: see MayManageUsers.
func NewStore(db *store.Store, jitRole rbac.Role) *Store {
	return &Store{db: db, Store: sqlusers.New(db.DB,
		store.AccountTables(),
		sqlusers.WithDomain(Domain),
		sqlusers.WithDefaultRole(jitRole),
	)}
}

var (
	_ webapi.UserStore      = (*Store)(nil)
	_ webapi.IdentityLinker = (*Store)(nil)
	_ rbac.GrantLoader      = (*Store)(nil)
)
