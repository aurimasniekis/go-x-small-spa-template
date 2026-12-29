package app_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

func ssoServer(t *testing.T, idp *oidctest.IDP, change func(*config.OIDC)) *apptest.Server {
	t.Helper()
	return apptest.NewWith(t, func(o *app.Options) { o.OIDC = []oidc.Option{oidc.WithNetPolicy(idp.NetPolicy())} }, func(c *config.Config) {
		c.Auth.OIDC = config.OIDC{Issuer: idp.Issuer(), ClientID: idp.ClientID(), ClientSecret: gxconfig.NewSecret(idp.ClientSecret()), Label: "Company", AllowPrivateNetwork: true}
		change(&c.Auth.OIDC)
	})
}

// signInSSO runs a whole sign-in in a new browser and returns it and where it
// ended.
func signInSSO(t *testing.T, s *apptest.Server, idp *oidctest.IDP) (*apptest.Client, *url.URL) {
	t.Helper()
	c := s.Anonymous().NoRedirects()
	redirect := func(path string) *url.URL {
		t.Helper()
		res := c.Do(t.Context(), http.MethodGet, path, nil, nil)
		_ = res.Body.Close()
		loc, err := res.Location()
		if err != nil {
			t.Fatalf("GET %s: %d %v", path, res.StatusCode, err)
		}
		return loc
	}
	auth := redirect("/api/v1/auth/sso/sso/start?next=/users")
	return c, redirect(idp.Authorize(t.Context(), auth.String()).RequestURI())
}

func TestSingleSignOn(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	linked := ssoServer(t, idp, func(*config.OIDC) {})
	if _, end := signInSSO(t, linked, idp); end.Path != "/sign-in" || end.Query().Get("sso_error") == "" {
		t.Errorf("an unknown identity ended at %s", end)
	}

	jit := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
	c, end := signInSSO(t, jit, idp)
	if end.Path != "/users" {
		t.Fatalf("ended at %s", end)
	}
	var me struct {
		Authenticated bool     `json:"authenticated"`
		Roles         []string `json:"roles"`
	}
	if c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me); !me.Authenticated || len(me.Roles) != 1 || me.Roles[0] != "viewer" {
		t.Errorf("signed in as %+v", me)
	}
}

func TestSingleSignOnWithoutProviderIsRecorded(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	// The server cannot use a provider that names another issuer.
	idp.ModifyDiscovery(func(doc map[string]any) { doc["issuer"] = "https://other.example.com" })
	s := ssoServer(t, idp, func(*config.OIDC) {})
	res := s.Anonymous().NoRedirects().Do(t.Context(), http.MethodGet, "/api/v1/auth/sso/sso/start", nil, nil)
	_ = res.Body.Close()
	if to := res.Header.Get("Location"); !strings.Contains(to, "sso_error=unavailable") {
		t.Fatalf("answered %d to %q", res.StatusCode, to)
	}
	admin := s.Admin()
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=login&limit=10", nil, &log)
	if !slices.ContainsFunc(log.Items, func(e auditEvent) bool { return e.Outcome == "failure" && e.Reason == "sso_unavailable" }) {
		t.Errorf("recorded %+v", log.Items)
	}
}
