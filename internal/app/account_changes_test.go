package app_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
	"github.com/aurimasniekis/go-x/auth/otp"
	"github.com/aurimasniekis/go-x/auth/webapi"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// lateStore runs around each account write of the store, so that a test can
// act after the sign-in API has checked a request and before it is stored.
type lateStore struct {
	*identity.Store
	around func(userID string, write func() error) error
}

func (s lateStore) ReplacePasswordHash(ctx context.Context, userID, oldHash, newHash string) (won bool, err error) {
	err = s.around(userID, func() error {
		won, err = s.Store.ReplacePasswordHash(ctx, userID, oldHash, newHash)
		return err
	})
	return won, err
}

func (s lateStore) BeginTOTP(ctx context.Context, userID string, secret []byte) error {
	return s.around(userID, func() error { return s.Store.BeginTOTP(ctx, userID, secret) })
}

func (s lateStore) EnableTOTP(ctx context.Context, userID string, secret []byte, step int64, codes [][]byte) (won bool, err error) {
	err = s.around(userID, func() error {
		won, err = s.Store.EnableTOTP(ctx, userID, secret, step, codes)
		return err
	})
	return won, err
}

func (s lateStore) DisableTOTP(ctx context.Context, userID string) error {
	return s.around(userID, func() error { return s.Store.DisableTOTP(ctx, userID) })
}

func (s lateStore) ReplaceRecoveryCodes(ctx context.Context, userID string, codes [][]byte) error {
	return s.around(userID, func() error { return s.Store.ReplaceRecoveryCodes(ctx, userID, codes) })
}

func (s lateStore) LinkIdentity(ctx context.Context, userID, issuer, subject string) error {
	return s.around(userID, func() error { return s.Store.LinkIdentity(ctx, userID, issuer, subject) })
}

func (s lateStore) UnlinkIdentity(ctx context.Context, userID, issuer, subject string) error {
	return s.around(userID, func() error { return s.Store.UnlinkIdentity(ctx, userID, issuer, subject) })
}

// storedAccount is everything the account writes can change.
func storedAccount(t *testing.T, s *apptest.Server, userID string) string {
	t.Helper()
	var out sql.NullString
	err := s.Store.DB.Read().QueryRowContext(t.Context(), `SELECT json_array(password_hash, hex(totp_secret), totp_enabled, totp_last_step,
		(SELECT json_group_array(hex(digest)) FROM user_recovery_codes WHERE user_id = users.id),
		(SELECT json_group_array(subject) FROM user_identities WHERE user_id = users.id))
		FROM users WHERE id = ?`, userID).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out.String
}

// account is a signed-in browser of a user of its own.
type account struct {
	t       *testing.T
	s       *apptest.Server
	idp     *oidctest.IDP
	id      string
	browser *apptest.Client
	// code is what confirms the enrollment that was started last.
	code string
}

func (a *account) enroll() {
	a.t.Helper()
	var e struct {
		Secret string `json:"secret"`
	}
	a.browser.Want(http.StatusOK, "POST", "/api/v1/auth/2fa/enroll", nil, &e)
	secret, err := otp.DecodeSecret(e.Secret)
	if err != nil {
		a.t.Fatal(err)
	}
	var totp otp.TOTP
	a.code = totp.Code(secret, totp.Step(time.Now()))
}

func (a *account) enable() {
	a.t.Helper()
	a.enroll()
	a.browser.Want(http.StatusOK, "POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": a.code}, nil)
	a.browser.Renewed()
}

// startLink goes to the identity provider and returns where it sends the
// browser back to.
func (a *account) startLink() *url.URL {
	a.t.Helper()
	var start struct {
		URL string `json:"url"`
	}
	a.browser.Want(http.StatusOK, "POST", "/api/v1/auth/sso/sso/link", nil, &start)
	return a.idp.Authorize(a.t.Context(), start.URL)
}

func (a *account) get(u *url.URL) (status int, to string) {
	a.t.Helper()
	res := a.browser.NoRedirects().Do(a.t.Context(), http.MethodGet, u.RequestURI(), nil, nil)
	_ = res.Body.Close()
	return res.StatusCode, res.Header.Get("Location")
}

// A session that never passed the second factor links no identity to an
// account that has one.
func TestLinkNeedsSecondFactorOfSession(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	s := apptest.NewWith(t, func(o *app.Options) {
		o.OIDC = []oidc.Option{oidc.WithNetPolicy(idp.NetPolicy())}
	}, func(c *config.Config) {
		c.Auth.OIDC = config.OIDC{Issuer: idp.Issuer(), ClientID: idp.ClientID(), ClientSecret: gxconfig.NewSecret(idp.ClientSecret()), Label: "Company", AllowPrivateNetwork: true}
	})
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	a := &account{t: t, s: s, idp: idp, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
	back := a.startLink()
	other := &account{t: t, s: s, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
	other.enable()
	before := storedAccount(t, s, bob.ID)

	status, to := a.get(back)
	loc, err := url.Parse(to)
	if err != nil || status != http.StatusSeeOther || loc.Query().Get("sso_error") != "failed" {
		t.Errorf("answered %d to %q", status, to)
	}
	if got := storedAccount(t, s, bob.ID); got != before {
		t.Errorf("stored %s, was %s", got, before)
	}
	if e := lastEvent(t, admin, "identity.link"); e.Outcome != "failure" || e.Reason != "account_changed" {
		t.Errorf("recorded %q %q", e.Outcome, e.Reason)
	}
}

// A session that ends while its request is being handled changes nothing: the
// store asks again in the transaction of the write.
func TestAccountChangeChecksSessionInWrite(t *testing.T) {
	t.Parallel()
	refused := func(method, path string, body any) func(*account) {
		return func(a *account) {
			a.t.Helper()
			a.browser.Want(http.StatusUnauthorized, method, path, body, nil)
		}
	}
	for _, tc := range []struct {
		name, audit string
		setup       func(*account)
		// request prepares the change and returns the request that makes it.
		request func(*account) func(*account)
	}{
		{name: "password", audit: "password.change", request: func(*account) func(*account) {
			return refused("POST", "/api/v1/auth/password",
				map[string]string{"current_password": apptest.AdminPassword, "new_password": "another long passphrase"})
		}},
		{name: "start two-factor", audit: "mfa.enroll_begin", request: func(*account) func(*account) {
			return refused("POST", "/api/v1/auth/2fa/enroll", nil)
		}},
		{name: "turn two-factor on", audit: "mfa.enroll_confirm", setup: (*account).enroll, request: func(a *account) func(*account) {
			return refused("POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": a.code})
		}},
		{name: "turn two-factor off", audit: "mfa.disable", setup: (*account).enable, request: func(*account) func(*account) {
			return refused("POST", "/api/v1/auth/2fa/disable", nil)
		}},
		{name: "recovery codes", audit: "mfa.recovery_codes_regenerate", setup: (*account).enable, request: func(*account) func(*account) {
			return refused("POST", "/api/v1/auth/2fa/recovery-codes", nil)
		}},
		{name: "link identity", audit: "identity.link", request: func(a *account) func(*account) {
			back := a.startLink()
			// A browser on its way back from the provider is redirected, not
			// answered 401.
			return func(a *account) {
				a.t.Helper()
				status, to := a.get(back)
				loc, err := url.Parse(to)
				if err != nil || status != http.StatusSeeOther || loc.Query().Get("sso_error") != "failed" {
					a.t.Errorf("answered %d to %q", status, to)
				}
			}
		}},
		{name: "unlink identity", audit: "identity.unlink", setup: func(a *account) {
			a.t.Helper()
			if status, to := a.get(a.startLink()); status != http.StatusSeeOther {
				a.t.Fatalf("link: %d %s", status, to)
			}
		}, request: func(a *account) func(*account) {
			var list struct {
				Identities []struct {
					ID string `json:"id"`
				} `json:"identities"`
			}
			a.browser.Want(http.StatusOK, "GET", "/api/v1/auth/identities", nil, &list)
			if len(list.Identities) != 1 {
				a.t.Fatalf("identities: %+v", list)
			}
			return refused("DELETE", "/api/v1/auth/identities/"+list.Identities[0].ID, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idp := oidctest.New(t)
			var mu sync.Mutex
			var late func(userID string, write func() error) error
			around := func(userID string, write func() error) error {
				mu.Lock()
				f := late
				mu.Unlock()
				if f == nil {
					return write()
				}
				return f(userID, write)
			}
			s := apptest.NewWith(t, func(o *app.Options) {
				o.OIDC = []oidc.Option{oidc.WithNetPolicy(idp.NetPolicy())}
				app.WrapUsers(o, func(st *identity.Store) webapi.UserStore { return lateStore{Store: st, around: around} })
			}, func(c *config.Config) {
				c.Auth.OIDC = config.OIDC{Issuer: idp.Issuer(), ClientID: idp.ClientID(), ClientSecret: gxconfig.NewSecret(idp.ClientSecret()), Label: "Company", AllowPrivateNetwork: true}
			})
			admin := s.Admin()
			var bob user
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
			a := &account{t: t, s: s, idp: idp, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
			if tc.setup != nil {
				tc.setup(a)
			}
			send := tc.request(a)
			before := storedAccount(t, s, bob.ID)

			writes := 0
			mu.Lock()
			late = func(userID string, write func() error) error {
				writes++
				if writes > 1 {
					return write()
				}
				if _, err := app.Sessions(s.App).RevokeUser(context.Background(), userID, "", "signed out everywhere"); err != nil {
					t.Error(err)
				}
				err := write()
				if !errors.Is(err, webapi.ErrAccountChanged) {
					t.Errorf("the write answered %v", err)
				}
				// Looked at here as well: the API takes a refused link back.
				if got := storedAccount(t, s, userID); got != before {
					t.Errorf("stored %s, was %s", got, before)
				}
				return err
			}
			mu.Unlock()
			send(a)

			if writes != 1 {
				t.Errorf("%d writes", writes)
			}
			if got := storedAccount(t, s, bob.ID); got != before {
				t.Errorf("stored %s, was %s", got, before)
			}
			if e := lastEvent(t, admin, tc.audit); e.Outcome != "failure" || e.Reason != "account_changed" {
				t.Errorf("recorded %q %q", e.Outcome, e.Reason)
			}
		})
	}
}
