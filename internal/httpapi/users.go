package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// UserBody creates or changes a user.
type UserBody struct {
	Username    string      `json:"username" maxLength:"64" doc:"A new name has 2 to 64 characters of a-z, 0-9, dot, dash and underscore. A shorter one that the user has already can be kept."`
	DisplayName string      `json:"display_name,omitempty" maxLength:"200"`
	Roles       []rbac.Role `json:"roles" doc:"Role IDs, as GET /access lists them"`
	Disabled    bool        `json:"disabled,omitempty"`
	Password    string      `json:"password,omitempty" writeOnly:"true" doc:"Sets a new password. Leave out to keep it, or for an account that signs in with SSO only."`
}

func (b UserBody) input() identity.UserInput {
	return identity.UserInput{Username: b.Username, DisplayName: b.DisplayName, Roles: b.Roles, Disabled: b.Disabled, Password: b.Password}
}

// AddUsers declares account administration.
func AddUsers(ops *Operations, users *identity.Users) {
	manage, tags := Can(identity.UsersManage), []string{"Users"}
	Add(ops, huma.Operation{OperationID: "list-users", Method: http.MethodGet, Path: "/users", Summary: "List users", Tags: tags}, manage,
		func(ctx context.Context, _ *struct{}) (*List[identity.User], error) {
			return ListOf(users.List(ctx))
		})
	Add(ops, huma.Operation{OperationID: "get-user", Method: http.MethodGet, Path: "/users/{id}", Summary: "Get a user", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*Versioned[identity.User], error) {
			return VersionedOf(users.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "create-user", Method: http.MethodPost, Path: "/users", Summary: "Create a user",
		Description: "A user created as disabled cannot sign in before an update enables them. Only an administrator can create an administrator: others who may manage users get 403.", Tags: tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body UserBody }) (*Versioned[identity.User], error) {
			return VersionedOf(users.Create(ctx, in.Body.input()))
		})
	Add(ops, huma.Operation{OperationID: "update-user", Method: http.MethodPut, Path: "/users/{id}", Summary: "Update a user",
		Description: "A new password or disabling the account ends its sessions and revokes its API tokens for good: enabling the account again brings none back. Disabling also turns off the webhooks the account added, and enabling leaves them off. A change of roles or names revokes nothing. " +
			"Nobody can change their own roles (403): another administrator does it. Only an administrator can change an administrator or make somebody one (403). " +
			"The last administrator who can sign in cannot be disabled or lose the role (409). Saving what is stored already changes and records nothing.", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body UserBody
		}) (*Versioned[identity.User], error) {
			return VersionedOf(users.Update(ctx, in.ID, in.Body.input(), Matches[identity.User](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "delete-user", Method: http.MethodDelete, Path: "/users/{id}", Summary: "Delete a user",
		Description: "Also ends the user's sessions, revokes their API tokens and turns off the webhooks they added. Only an administrator can delete an administrator (403), and the last one who can sign in stays (409).", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, users.Delete(ctx, in.ID) })
	Add(ops, huma.Operation{OperationID: "reset-user-two-factor", Method: http.MethodPost, Path: "/users/{id}/reset-two-factor",
		Summary: "Turn a user's second factor off", Description: "Also ends the user's sessions and revokes their API tokens for good, with or without a second factor to turn off. Only an administrator can do this to an administrator (403).", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, users.ResetTwoFactor(ctx, in.ID) })
}
