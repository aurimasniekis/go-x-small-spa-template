package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/mcpserver"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/setup"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Core is what the operations every installation has need.
type Core struct {
	Info        buildinfo.Info
	Store       *store.Store
	Users       *identity.Users
	Setup       *setup.Service
	Health      *health.Checker
	Permissions []identity.Permission
	// Features says of every module whether it is on.
	Features map[string]bool
}

// Features is what the interface needs to know to draw itself.
type Features struct {
	Name     string          `json:"name" doc:"Name of this installation"`
	Version  string          `json:"version"`
	Timezone string          `json:"timezone" doc:"IANA time zone to show times in; empty: the browser's"`
	Features map[string]bool `json:"features" doc:"Every optional module, and whether it is on; keeps_api_tokens: false, as disabling an account, a new password and a two-factor reset revoke its API tokens for good; stops_webhooks: disabling or deleting an account turns off the webhooks it added"`
}

// PermissionInfo is a permission as people see it.
type PermissionInfo struct {
	ID    string `json:"id" doc:"object:action"`
	Label string `json:"label"`
}

// Access is every role and permission of this installation.
type Access struct {
	Roles       []identity.RoleInfo `json:"roles" doc:"Weakest first"`
	Permissions []PermissionInfo    `json:"permissions"`
}

// Preferences are the caller's interface preferences.
type Preferences struct {
	Value map[string]any `json:"value" doc:"Only the interface knows what is in it; at most 64 KiB"`
}

// SetupState says whether the first administrator is still to be made.
type SetupState struct {
	Required bool `json:"required"`
}

// SetupInput creates the first administrator.
type SetupInput struct {
	Token       string `json:"token" writeOnly:"true" maxLength:"200" doc:"The one-time token from the server's log"`
	Username    string `json:"username" maxLength:"64"`
	DisplayName string `json:"display_name,omitempty" maxLength:"200"`
	Password    string `json:"password" writeOnly:"true" maxLength:"1024"`
}

func excluded() map[string]any { return map[string]any{mcpserver.ExtClass: "excluded"} }

// AddCore declares the operations that are always there.
func AddCore(ops *Operations, c Core) {
	system := []string{"System"}
	Add(ops, huma.Operation{OperationID: "get-setup", Method: http.MethodGet, Path: "/setup", Summary: "Whether the server still needs its first administrator",
		Tags: []string{"Setup"}}, Public(),
		func(ctx context.Context, _ *struct{}) (*Body[SetupState], error) {
			required, err := c.Setup.Required(ctx)
			return BodyOf(SetupState{Required: required}, err)
		})
	Add(ops, huma.Operation{OperationID: "complete-setup", Method: http.MethodPost, Path: "/setup", Summary: "Create the first administrator",
		Description: "Needs the one-time token the server logs while no user exists. Answers 404 once one does. Sign in afterwards.",
		Tags:        []string{"Setup"}, DefaultStatus: http.StatusCreated}, Public(),
		func(ctx context.Context, in *struct{ Body SetupInput }) (*Body[identity.User], error) {
			return BodyOf(c.Setup.Complete(ctx, in.Body.Token, identity.UserInput{
				Username: in.Body.Username, DisplayName: in.Body.DisplayName, Password: in.Body.Password}))
		})
	Add(ops, huma.Operation{OperationID: "get-features", Method: http.MethodGet, Path: "/features", Summary: "What this installation has", Tags: system}, SignedIn(),
		func(ctx context.Context, _ *struct{}) (*Body[Features], error) {
			g, err := settings.General.Get(ctx, c.Store.Read())
			return BodyOf(Features{Name: g.InstanceName, Version: c.Info.Version, Timezone: g.Timezone, Features: c.Features}, err)
		})
	access := Access{Roles: identity.Roles(c.Permissions), Permissions: []PermissionInfo{}}
	for _, p := range c.Permissions {
		access.Permissions = append(access.Permissions, PermissionInfo{ID: p.String(), Label: p.Label})
	}
	Add(ops, huma.Operation{OperationID: "get-access", Method: http.MethodGet, Path: "/access", Summary: "Roles and permissions", Tags: system}, SignedIn(),
		func(context.Context, *struct{}) (*Body[Access], error) { return BodyOf(access, nil) })
	Add(ops, huma.Operation{OperationID: "get-version", Method: http.MethodGet, Path: "/version", Summary: "Server version", Tags: system}, SignedIn(),
		func(context.Context, *struct{}) (*Body[buildinfo.Info], error) { return BodyOf(c.Info, nil) })
	Add(ops, huma.Operation{OperationID: "get-health", Method: http.MethodGet, Path: "/health", Summary: "Health checks with details", Tags: system}, Can(identity.SystemRead),
		func(ctx context.Context, _ *struct{}) (*Body[health.Report], error) {
			return BodyOf(c.Health.Evaluate(ctx), nil)
		})
	Add(ops, huma.Operation{OperationID: "get-preferences", Method: http.MethodGet, Path: "/preferences", Summary: "My interface preferences",
		Tags: []string{"Preferences"}, Extensions: excluded()}, SignedIn(),
		func(ctx context.Context, _ *struct{}) (*Body[Preferences], error) {
			id, err := caller(ctx)
			if err != nil {
				return nil, err
			}
			v, err := c.Users.Preferences(ctx, id)
			return BodyOf(Preferences{Value: v}, err)
		})
	Add(ops, huma.Operation{OperationID: "update-preferences", Method: http.MethodPut, Path: "/preferences", Summary: "Replace my interface preferences",
		Tags: []string{"Preferences"}, Extensions: excluded()}, SignedIn(),
		func(ctx context.Context, in *struct{ Body Preferences }) (*Body[Preferences], error) {
			id, err := caller(ctx)
			if err != nil {
				return nil, err
			}
			if err := c.Users.SetPreferences(ctx, id, in.Body.Value); err != nil {
				return nil, err
			}
			v, err := c.Users.Preferences(ctx, id)
			return BodyOf(Preferences{Value: v}, err)
		})
}

// caller is the ID of the signed-in user.
func caller(ctx context.Context) (string, error) {
	p, ok := webapi.PrincipalFrom(ctx)
	if !ok {
		return "", apperr.New(apperr.CodeUnauthenticated, "sign in or send an API token")
	}
	return p.UserID, nil
}
