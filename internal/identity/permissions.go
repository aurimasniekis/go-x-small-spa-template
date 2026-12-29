// Package identity holds users, their roles and what each role may do.
package identity

import (
	"slices"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// Domain is the only RBAC domain: the server has no tenants.
const Domain = config.Name

// Permissions of the template's own operations. A module declares its own.
//
//nolint:gochecknoglobals // read-only definitions
var (
	SettingsRead    = rbac.Permission{Object: "settings", Action: "read"}
	SettingsManage  = rbac.Permission{Object: "settings", Action: "manage"}
	SystemRead      = rbac.Permission{Object: "system", Action: "read"}
	UsersManage     = rbac.Permission{Object: "users", Action: "manage"}
	AuditRead       = rbac.Permission{Object: "audit", Action: "read"}
	JobsRead        = rbac.Permission{Object: "jobs", Action: "read"}
	JobsRun         = rbac.Permission{Object: "jobs", Action: "run"}
	StorageRead     = rbac.Permission{Object: "storage", Action: "read"}
	StorageManage   = rbac.Permission{Object: "storage", Action: "manage"}
	MCPRead         = rbac.Permission{Object: "mcp", Action: "read"}
	WebhooksRead    = rbac.Permission{Object: "webhooks", Action: "read"}
	WebhooksManage  = rbac.Permission{Object: "webhooks", Action: "manage"}
	TerraLinkManage = rbac.Permission{Object: "terralink", Action: "manage"}
)

// Roles, from weakest to strongest.
const (
	RoleViewer rbac.Role = "viewer"
	RoleEditor rbac.Role = "editor"
	RoleAdmin  rbac.Role = "admin"
)

// RoleInfo describes a role to people.
type RoleInfo struct {
	ID          rbac.Role `json:"id"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions" doc:"What the role may do, as object:action; * matches anything"`
}

// Permission is a permission of an enabled module.
type Permission struct {
	rbac.Permission
	Label string
	// From is the weakest role that holds it.
	From rbac.Role
}

//nolint:gochecknoglobals // read-only definitions
var roles = []RoleInfo{
	{ID: RoleViewer, Label: "Viewer", Description: "Sees the application's content."},
	{ID: RoleEditor, Label: "Editor", Description: "Also changes the application's content."},
	{ID: RoleAdmin, Label: "Administrator", Description: "Does everything, including users and settings."},
}

// Roles describes every role, weakest first, with what it holds of perms.
func Roles(perms []Permission) []RoleInfo {
	p := Policy(perms)
	out := slices.Clone(roles)
	for i := range out {
		out[i].Permissions = []string{}
		for _, perm := range p.Roles[out[i].ID] {
			out[i].Permissions = append(out[i].Permissions, perm.String())
		}
	}
	return out
}

// Policy returns the permissions of every role: those of perms that start at
// it or at a weaker one. Administrators hold everything.
func Policy(perms []Permission) rbac.Policy {
	p := rbac.Policy{Roles: map[rbac.Role][]rbac.Permission{}}
	rank := map[rbac.Role]int{}
	for i, r := range roles {
		rank[r.ID] = i
		p.Order = append(p.Order, r.ID)
		p.Roles[r.ID] = []rbac.Permission{}
		for _, perm := range perms {
			if from, ok := rank[perm.From]; ok && from <= i {
				p.Roles[r.ID] = append(p.Roles[r.ID], perm.Permission)
			}
		}
	}
	p.Roles[RoleAdmin] = []rbac.Permission{{Object: rbac.Wildcard, Action: rbac.Wildcard}}
	return p
}

// MayManageUsers reports whether whoever holds r may manage accounts, given the
// permissions perms of the enabled modules.
func MayManageUsers(perms []Permission, r rbac.Role) bool {
	return rbac.Covers(Policy(perms).Roles[r], []rbac.Permission{UsersManage})
}

// ValidRole reports whether r is a role.
func ValidRole(r rbac.Role) bool {
	return slices.ContainsFunc(roles, func(i RoleInfo) bool { return i.ID == r })
}
