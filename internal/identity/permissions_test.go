package identity_test

import (
	"testing"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// A role manages users by the permission itself, not by its name.
func TestMayManageUsers(t *testing.T) {
	perms := []identity.Permission{{Permission: identity.UsersManage, From: identity.RoleEditor}}
	for role, want := range map[rbac.Role]bool{"": false, identity.RoleViewer: false, identity.RoleEditor: true, identity.RoleAdmin: true} {
		if got := identity.MayManageUsers(perms, role); got != want {
			t.Errorf("%q: %t, want %t", role, got, want)
		}
	}
}
