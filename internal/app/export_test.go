package app

import (
	"context"
	"sync"

	"github.com/aurimasniekis/go-x/auth/rbac"
)

// AuditBytes gives the size expression of an audit event to the tests, so they
// measure events the way the storage page does.
func AuditBytes() string { return auditBytes() }

// RedefineRoles lets a test change what a role means on a running server, for
// change streams only: define replaces a role's permissions, and nil brings
// back its own. Call RedefineRoles before a stream opens.
func RedefineRoles(a *App) (define func(rbac.Role, []rbac.Permission)) {
	var mu sync.Mutex
	changed, original := map[rbac.Role][]rbac.Permission{}, a.rolePermissions
	a.rolePermissions = func(r rbac.Role) []rbac.Permission {
		mu.Lock()
		defer mu.Unlock()
		if p := changed[r]; p != nil {
			return p
		}
		return original(r)
	}
	return func(r rbac.Role, p []rbac.Permission) {
		mu.Lock()
		defer mu.Unlock()
		changed[r] = p
	}
}

// FailTokenScope makes the look up of what a token is limited to fail.
func FailTokenScope(a *App, err error) {
	a.tokenScope = func(context.Context, string) ([]rbac.Permission, error) { return nil, err }
}
