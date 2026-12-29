package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// signInRows counts what a sign-in can add.
func signInRows(t *testing.T, s *apptest.Server) (out string) {
	t.Helper()
	err := s.Store.DB.Read().QueryRowContext(t.Context(), `SELECT json_array((SELECT count(*) FROM users),
		(SELECT count(*) FROM user_identities), (SELECT count(*) FROM auth_sessions))`).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A linked identity of a disabled or deleted account signs nobody in: the
// browser goes back to the sign-in page, as for an identity with no account.
// Only provisioning gives the identity of a deleted account a new one.
func TestSingleSignOnOfEndedAccount(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	for _, provisioning := range []struct {
		name, mode, reason string
	}{
		{"without provisioning", "", "sso_unknown_identity"},
		{"with provisioning", config.ProvisionJIT, "sso_not_allowed"},
	} {
		for _, deleted := range []bool{false, true} {
			name := "disabled " + provisioning.name
			if deleted {
				name = "deleted " + provisioning.name
			}
			t.Run(name, func(t *testing.T) {
				// The first sign-in makes the account and its link.
				s := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
				_, _ = signInSSO(t, s, idp)
				s.Reconfigure(func(c *config.Config) { c.Auth.OIDC.Provisioning = provisioning.mode })
				admin := s.Admin()
				var users list[user]
				admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
				var id, username string
				for _, u := range users.Items {
					if u.Username != apptest.AdminName {
						id, username = u.ID, u.Username
					}
				}
				if deleted {
					admin.Want(http.StatusNoContent, "DELETE", "/api/v1/users/"+id, nil, nil)
				} else {
					admin.Put(http.StatusOK, "/api/v1/users/"+id,
						map[string]any{"username": username, "roles": []string{"viewer"}, "disabled": true}, nil)
				}
				before := signInRows(t, s)

				c, end := signInSSO(t, s, idp)

				if deleted && provisioning.mode == config.ProvisionJIT {
					// Nothing remembers a deleted account: this is a first sign-in.
					if end.Path != "/users" {
						t.Errorf("ended at %s", end)
					}
					if got := signInRows(t, s); got == before {
						t.Errorf("no new account: stored %s", got)
					}
					return
				}
				if end.Path != "/sign-in" || end.Query().Get("sso_error") != "not_allowed" {
					t.Errorf("ended at %s", end)
				}
				if got := signInRows(t, s); got != before {
					t.Errorf("stored %s, was %s", got, before)
				}
				var me struct {
					Authenticated bool `json:"authenticated"`
				}
				if c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me); me.Authenticated {
					t.Error("the browser is signed in")
				}
				if e := lastEvent(t, admin, "login"); e.Outcome != "denied" || e.Reason != provisioning.reason {
					t.Errorf("recorded %q %q", e.Outcome, e.Reason)
				}
			})
		}
	}
}
