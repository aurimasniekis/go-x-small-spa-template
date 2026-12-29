package app

import (
	"fmt"
	"strings"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// jitRole is the role of the accounts that single sign-on creates, empty when it
// creates none.
func (a *App) jitRole() rbac.Role {
	c := a.cfg.Auth.OIDC
	if !c.Enabled() || c.Mode() != config.ProvisionJIT {
		return ""
	}
	return rbac.Role(c.Role())
}

// checkJITRole refuses a jit_role that is no role, or one that may manage
// users while single sign-on creates accounts. It needs the permissions only.
func (a *App) checkJITRole() error {
	c := a.cfg.Auth.OIDC
	if !c.Enabled() {
		return nil
	}
	if !identity.ValidRole(rbac.Role(c.Role())) {
		return fmt.Errorf("auth.oidc.jit_role: %q is not a role", c.Role())
	}
	if role := a.jitRole(); role != "" && identity.MayManageUsers(a.permissions(), role) {
		return fmt.Errorf("auth.oidc.jit_role: %q may manage users, so whoever signs up through single sign-on could too; "+
			"set it to a role that cannot, such as %q, or set auth.oidc.provisioning to link", role, identity.RoleViewer)
	}
	return nil
}

// ssoOptions turns auth.oidc into the sign-in API's single sign-on options:
// none when no issuer is configured. Pending flows are kept in the database,
// their PKCE verifiers sealed and their digests keyed, so a copy of the
// database cannot replay or forge one.
func (a *App) ssoOptions(extra []oidc.Option) ([]webapi.Option, error) {
	c := a.cfg.Auth.OIDC
	if !c.Enabled() {
		return nil, nil
	}
	// New has checked what the users module declares, before the database was
	// opened. Here the permissions of every module are known.
	if err := a.checkJITRole(); err != nil {
		return nil, err
	}
	key, err := a.Store.Keys.MAC(store.KeySecret, []byte("oidc-state"))
	if err != nil {
		return nil, err
	}
	client := oidc.NewClient(sqlstore.OIDCStates(a.Store.DB), append([]oidc.Option{
		oidc.WithSealer(a.Store.Keys.Sealer(store.KeySecret)), oidc.WithDigestKey(key),
		oidc.WithNamespace(config.Name), oidc.WithLogger(a.log),
	}, extra...)...)
	p := oidc.Provider{
		ID: c.ProviderID(), Issuer: c.IssuerURL(), ClientID: strings.TrimSpace(c.ClientID),
		ClientSecret: strings.TrimSpace(c.ClientSecret.Value()), Scopes: c.Scopes, AllowPrivateNetwork: c.AllowPrivateNetwork,
	}
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("auth.oidc: %w", err)
	}
	out := []webapi.Option{
		webapi.WithOIDC(client, webapi.SSOProvider{Provider: p, Label: c.Label}),
		webapi.WithSSOPaths("/", "/sign-in"),
		webapi.WithSSOSecondFactor(c.RequireSecondFactor),
	}
	if c.Mode() == config.ProvisionJIT {
		out = append(out, webapi.WithJIT(oidc.JITRules{EmailDomains: c.EmailDomains, Groups: c.Groups}))
		if len(c.EmailDomains) == 0 && len(c.Groups) == 0 {
			a.log.Warn("auth.oidc.provisioning is jit without email_domains or groups: everyone the provider signs in gets an account", "role", c.Role())
		}
	}
	a.log.Info("single sign-on configured", "provider", p.ID, "issuer", p.Issuer, "provisioning", c.Mode(),
		"callback", a.cfg.PublicURL()+httpapi.Prefix+"/auth/sso/"+p.ID+"/callback")
	return out, nil
}
