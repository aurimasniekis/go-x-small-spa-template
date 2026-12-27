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
	// As a load of the roles does: earlier answers no longer count.
	swap := func(next *rbac.Engine) (old *rbac.Engine) {
		a.rights.mu.Lock()
		defer a.rights.mu.Unlock()
		old, a.rights.engine = a.rights.engine, next
		a.rights.gen++
		return old
	}
	old := swap(engine)
	return func() { swap(old) }, nil
}

// BeforeRolesLoad runs hook before every load of the roles that streams are
// answered from. An error of the hook makes the load fail.
func BeforeRolesLoad(a *App, hook func(context.Context) error) {
	a.rights.loading.Lock()
	defer a.rights.loading.Unlock()
	load := a.rights.load
	a.rights.load = func(ctx context.Context) error {
		if err := hook(ctx); err != nil {
			return err
		}
		return load(ctx)
	}
}

// FailTokenScope makes the look up of what a token is limited to fail.
func FailTokenScope(a *App, err error) {
	a.tokenScope = func(context.Context, string) ([]rbac.Permission, error) { return nil, err }
}
