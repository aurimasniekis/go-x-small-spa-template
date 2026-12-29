package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// Single sign-on creates no account before the first administrator exists: the
// attempt is refused, and nothing is stored for it.
func TestSingleSignOnBeforeFirstAccount(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	s := apptest.NewWith(t, func(o *app.Options) { o.OIDC = []oidc.Option{oidc.WithNetPolicy(idp.NetPolicy())} },
		noBootstrap, func(c *config.Config) {
			c.Auth.OIDC = config.OIDC{Issuer: idp.Issuer(), ClientID: idp.ClientID(), ClientSecret: gxconfig.NewSecret(idp.ClientSecret()),
				Label: "Company", AllowPrivateNetwork: true, Provisioning: config.ProvisionJIT}
		})
	if !required(s) {
		t.Fatal("a server without users does not ask for setup")
	}

	c, end := signInSSO(t, s, idp)

	if end.Path != "/sign-in" || end.Query().Get("sso_error") == "" {
		t.Errorf("ended at %s", end)
	}
	var me struct {
		Authenticated bool `json:"authenticated"`
	}
	if c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me); me.Authenticated {
		t.Error("the browser is signed in")
	}
	if got := signInRows(t, s); got != "[0,0,0]" {
		t.Errorf("users, identities and sessions stored: %s", got)
	}
	if !required(s) {
		t.Error("setup is closed")
	}
}

// The e-mail address of a new single sign-on account is stored only when the
// provider says it is verified.
func TestSingleSignOnStoresVerifiedEmailOnly(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	s := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
	for _, tc := range []struct {
		name, subject, email string
		verified             bool
	}{
		{"verified", "subject-verified", "ada@example.com", true},
		{"not verified", "subject-unverified", "grace@example.com", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idp.ResetClaims()
			idp.ModifyClaims(func(c map[string]any) {
				c["sub"], c["email"], c["email_verified"] = tc.subject, tc.email, tc.verified
			})
			if _, end := signInSSO(t, s, idp); end.Path != "/users" {
				t.Fatalf("ended at %s", end)
			}
			var email string
			var verified bool
			err := s.Store.DB.Read().QueryRowContext(t.Context(), `SELECT u.email, u.email_verified_at > 0 FROM users u
				JOIN user_identities i ON i.user_id = u.id WHERE i.subject = ?`, tc.subject).Scan(&email, &verified)
			if err != nil {
				t.Fatal(err)
			}
			wantEmail := ""
			if tc.verified {
				wantEmail = tc.email
			}
			if email != wantEmail || verified != tc.verified {
				t.Errorf("stored address %q, verified %v; want %q, verified %v", email, verified, wantEmail, tc.verified)
			}
		})
	}
}
