package app_test

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// Single sign-on may not create accounts that manage users. Where it creates no
// account, the role is not used.
func TestSingleSignOnRoleThatManagesUsers(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{config.ProvisionJIT, ""} {
		t.Run("provisioning "+mode, func(t *testing.T) {
			t.Parallel()
			a, err := app.New(t.Context(), config.Config{
				Data: config.Data{Dir: t.TempDir()}, Features: config.AllFeatures(),
				HTTP: config.HTTP{ExternalURL: "http://127.0.0.1"},
				Auth: config.Auth{OIDC: config.OIDC{Issuer: "https://id.example.com", ClientID: "client", Provisioning: mode, JITRole: "admin"}},
			}, app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: apptest.PasswordParams()})
			if err == nil {
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if mode != config.ProvisionJIT {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "auth.oidc.jit_role") {
				t.Errorf("started with %v", err)
			}
		})
	}
}
