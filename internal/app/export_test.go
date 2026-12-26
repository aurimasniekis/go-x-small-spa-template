package app

import (
	"context"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// AuditBytes gives the size expression of an audit event to the tests, so they
// measure events the way the storage page does.
func AuditBytes() string { return auditBytes() }

// RemovePermission changes what a role means on a running server: role holds
// every permission it did, except gone. Open streams are answered by the new
// definition, the rest of the server is not. restore undoes it.
func RemovePermission(ctx context.Context, a *App, role rbac.Role, gone rbac.Permission) (restore func(), err error) {
	policy := identity.Policy(a.permissions())
	// Spelled out, as an administrator holds everything by a wildcard.
	had := policy.Roles[role]
	policy.Roles[role] = nil
	for _, p := range a.permissions() {
		if p.Permission != gone && rbac.Covers(had, []rbac.Permission{p.Permission}) {
			policy.Roles[role] = append(policy.Roles[role], p.Permission)
		}
	}
	engine, err := rbac.New(ctx, policy, identity.NewStore(a.Store))
	if err != nil {
		return nil, err
	}
	old := a.rights.Swap(engine)
	return func() { a.rights.Store(old) }, nil
}
