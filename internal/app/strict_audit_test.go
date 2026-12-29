package app_test

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// auditFailures are the two ways the entry of a change cannot be stored: the
// write of it fails, or the commit of the transaction that holds it does.
var auditFailures = map[string]func(action string) []string{
	"write": func(action string) []string {
		return []string{`CREATE TRIGGER audit_fails BEFORE INSERT ON audit_events WHEN NEW.action = '` + action +
			`' BEGIN SELECT RAISE(ABORT, 'full'); END`}
	},
	"commit": func(action string) []string {
		return []string{
			`CREATE TABLE IF NOT EXISTS test_parent (id INTEGER PRIMARY KEY)`,
			`CREATE TABLE IF NOT EXISTS test_child (parent INTEGER REFERENCES test_parent DEFERRABLE INITIALLY DEFERRED)`,
			`CREATE TRIGGER audit_fails AFTER INSERT ON audit_events WHEN NEW.action = '` + action +
				`' BEGIN INSERT INTO test_child VALUES (1); END`,
		}
	},
}

func breakAudit(t *testing.T, s *apptest.Server, how, action string) (mend func()) {
	t.Helper()
	for _, q := range auditFailures[how](action) {
		execSQL(t, s, q)
	}
	return func() { t.Helper(); execSQL(t, s, `DROP TRIGGER audit_fails`) }
}

// successes are the entries of an action that did what it names.
func successes(t *testing.T, c *apptest.Client, action string) (out []auditEvent) {
	t.Helper()
	var log list[auditEvent]
	c.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=100&action="+action, nil, &log)
	for _, e := range log.Items {
		if e.Outcome == "success" {
			out = append(out, e)
		}
	}
	return out
}

// accountState is what the changes of a signed-in user can write, the tokens
// included.
func accountState(t *testing.T, s *apptest.Server, userID string) string {
	t.Helper()
	var live, used int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM auth_api_tokens WHERE revoked_at = 0),
		(SELECT count(*) FROM user_recovery_codes WHERE used_at <> 0)`).Scan(&live, &used); err != nil {
		t.Fatal(err)
	}
	return storedAccount(t, s, userID) + " live tokens: " + strconv.Itoa(live) + " used codes: " + strconv.Itoa(used)
}

// A change that stays is stored with its audit entry or not at all, and has
// exactly one entry that names who made it.
func TestAccountChangeAndItsEntryAreOne(t *testing.T) {
	t.Parallel()
	// attempt makes the request once and says whether the client was told that
	// it failed (false) or that it was done (true).
	type attempt func() bool
	answers := func(a *account, ok int, client func() *apptest.Client, method, path string, body any) attempt {
		return func() bool {
			a.t.Helper()
			res := client().Do(a.t.Context(), method, path, body, nil)
			_ = res.Body.Close()
			if res.StatusCode != ok && res.StatusCode != http.StatusInternalServerError {
				a.t.Fatalf("%s %s answered %d", method, path, res.StatusCode)
			}
			return res.StatusCode == ok
		}
	}
	own := func(a *account) func() *apptest.Client { return func() *apptest.Client { return a.browser } }
	link := func(a *account) bool {
		a.t.Helper()
		status, to := a.get(a.startLink())
		loc, err := url.Parse(to)
		if err != nil || status != http.StatusSeeOther {
			a.t.Fatalf("link answered %d to %q", status, to)
		}
		switch loc.Query().Get("sso_error") {
		case "":
			return true
		case "failed":
			return false
		}
		a.t.Fatalf("link ended at %s", to)
		return false
	}
	for _, tc := range []struct {
		action string
		// request prepares the change and returns how to ask for it.
		request func(a *account) attempt
		// second is the entry that carries what is only known afterwards.
		second, detail string
	}{
		{action: "password.change", second: "password.change_sessions", detail: "sessions_revoked", request: func(a *account) attempt {
			a.s.SignIn("bob", apptest.AdminPassword) // a session for the change to end
			return answers(a, http.StatusOK, own(a), "POST", "/api/v1/auth/password",
				map[string]string{"current_password": apptest.AdminPassword, "new_password": "another long passphrase"})
		}},
		{action: "mfa.enroll_begin", request: func(a *account) attempt {
			return answers(a, http.StatusOK, own(a), "POST", "/api/v1/auth/2fa/enroll", nil)
		}},
		{action: "mfa.enable", request: func(a *account) attempt {
			a.enroll()
			return answers(a, http.StatusOK, own(a), "POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": a.code})
		}},
		{action: "mfa.disable", request: func(a *account) attempt {
			a.enable()
			return answers(a, http.StatusNoContent, own(a), "POST", "/api/v1/auth/2fa/disable", nil)
		}},
		{action: "mfa.recovery_codes_regenerate", request: func(a *account) attempt {
			a.enable()
			return answers(a, http.StatusOK, own(a), "POST", "/api/v1/auth/2fa/recovery-codes", nil)
		}},
		{action: "mfa.recovery_code_used", request: func(a *account) attempt {
			a.enroll()
			var on struct {
				Codes []string `json:"recovery_codes"`
			}
			a.browser.Want(http.StatusOK, "POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": a.code}, &on)
			half := a.s.SignIn("bob", apptest.AdminPassword)
			return answers(a, http.StatusOK, func() *apptest.Client { return half }, "POST", "/api/v1/auth/login/2fa",
				map[string]string{"recovery_code": on.Codes[0]})
		}},
		{action: "identity.link", request: func(a *account) attempt {
			return func() bool { a.t.Helper(); return link(a) }
		}},
		{action: "identity.unlink", second: "identity.unlink_sessions", detail: "sessions_ended", request: func(a *account) attempt {
			if !link(a) {
				a.t.Fatal("not linked")
			}
			var list struct {
				Identities []struct {
					ID string `json:"id"`
				} `json:"identities"`
			}
			a.browser.Want(http.StatusOK, "GET", "/api/v1/auth/identities", nil, &list)
			// A session from single sign-on for the unlink to end.
			if _, end := signInSSO(a.t, a.s, a.idp); end.Query().Get("sso_error") != "" {
				a.t.Fatalf("sign-in ended at %s", end)
			}
			return answers(a, http.StatusNoContent, own(a), "DELETE", "/api/v1/auth/identities/"+list.Identities[0].ID, nil)
		}},
		{action: "token.revoke", request: func(a *account) attempt {
			token := issue(a.t, a.browser, "*", "*")
			return answers(a, http.StatusNoContent, own(a), "DELETE", "/api/v1/auth/tokens/"+token.ID, nil)
		}},
	} {
		for how := range auditFailures {
			t.Run(tc.action+"/"+how, func(t *testing.T) {
				t.Parallel()
				idp := oidctest.New(t)
				s := ssoServer(t, idp, func(*config.OIDC) {})
				admin := s.Admin()
				var bob user
				admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
				a := &account{t: t, s: s, idp: idp, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
				ask := tc.request(a)
				before := accountState(t, s, bob.ID)

				mend := breakAudit(t, s, how, tc.action)
				if ask() {
					t.Error("the client was told that it was done")
				}
				if got := accountState(t, s, bob.ID); got != before {
					t.Errorf("stored %s, was %s", got, before)
				}
				if got := successes(t, admin, tc.action); len(got) != 0 {
					t.Errorf("recorded %+v", got)
				}
				mend()

				if !ask() {
					t.Fatal("refused with a working audit log")
				}
				if got := accountState(t, s, bob.ID); got == before {
					t.Error("nothing was changed")
				}
				// A code is used while signing in, before the session is bob's.
				via := "session"
				if tc.action == "mfa.recovery_code_used" {
					via = ""
				}
				got := successes(t, admin, tc.action)
				if len(got) != 1 || got[0].Actor.Name != "bob" || got[0].Actor.Via != via || got[0].Meta.IP != "127.0.0.1" || got[0].Meta.RequestID == "" {
					t.Fatalf("recorded %+v", got)
				}
				if tc.second == "" {
					return
				}
				if _, ok := got[0].Details[tc.detail]; ok {
					t.Errorf("the entry of the change already counts: %v", got[0].Details)
				}
				then := successes(t, admin, tc.second)
				if len(then) != 1 || then[0].Actor.Name != "bob" || then[0].Details[tc.detail] != float64(1) {
					t.Errorf("recorded %+v", then)
				}
			})
		}
	}
}

// The account a first single sign-on makes is stored with its entry.
func TestSingleSignOnAccountAndItsEntryAreOne(t *testing.T) {
	t.Parallel()
	for how := range auditFailures {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			idp := oidctest.New(t)
			s := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
			admin := s.Admin()
			accounts := func() (users, identities int) {
				t.Helper()
				err := s.Store.Read().QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM user_identities)`).
					Scan(&users, &identities)
				if err != nil {
					t.Fatal(err)
				}
				return users, identities
			}

			mend := breakAudit(t, s, how, "user.signup")
			if _, end := signInSSO(t, s, idp); end.Query().Get("sso_error") != "failed" {
				t.Errorf("ended at %s", end)
			}
			if u, i := accounts(); u != 1 || i != 0 {
				t.Errorf("%d users and %d identities", u, i)
			}
			if got := successes(t, admin, "user.signup"); len(got) != 0 {
				t.Errorf("recorded %+v", got)
			}
			mend()

			c, end := signInSSO(t, s, idp)
			var me struct {
				User struct {
					ID       string `json:"id"`
					Username string `json:"username"`
				} `json:"user"`
			}
			c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me)
			got := successes(t, admin, "user.signup")
			if end.Path != "/users" || len(got) != 1 || me.User.ID == "" || got[0].Target.ID != me.User.ID || got[0].Actor.Name != me.User.Username {
				t.Errorf("ended at %s as %+v, recorded %+v", end, me.User, got)
			}
		})
	}
}

// A new session or API token is not handed out when its entry cannot be
// stored.
func TestNothingHandedOutWithoutEntry(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	mend := breakAudit(t, s, "write", "login")
	browser := s.Anonymous()
	browser.Want(http.StatusInternalServerError, "POST", "/api/v1/auth/login",
		map[string]string{"username": apptest.AdminName, "password": apptest.AdminPassword}, nil)
	browser.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
	mend()

	mend = breakAudit(t, s, "write", "token.issue")
	var out issuedToken
	admin.Want(http.StatusInternalServerError, "POST", "/api/v1/auth/tokens",
		map[string]any{"name": "test", "permissions": []map[string]string{{"object": "*", "action": "*"}}}, &out)
	var live int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM auth_api_tokens WHERE revoked_at = 0`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if out.Token != "" || live != 0 {
		t.Errorf("%d tokens usable, the answer had one: %t", live, out.Token != "")
	}
	mend()
}

// A sign-out that cannot end the session says so and leaves the browser signed
// in, to try again. Ending access never waits for the audit log.
func TestSignOutThatFails(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	browser := s.SignIn(apptest.AdminName, apptest.AdminPassword)
	execSQL(t, s, `CREATE TRIGGER keep_session BEFORE UPDATE OF revoked_at ON auth_sessions BEGIN SELECT RAISE(ABORT, 'no'); END`)
	h := browser.Want(http.StatusInternalServerError, "POST", "/api/v1/auth/logout", nil, nil)
	if got := h.Values("Set-Cookie"); len(got) != 0 {
		t.Errorf("the cookie changed: %d", len(got))
	}
	browser.Want(http.StatusOK, "GET", myPreferences, nil, nil)
	if e := lastEvent(t, admin, "logout"); e.Outcome != "failure" || e.Reason != "internal_error" {
		t.Errorf("recorded %+v", e)
	}
	execSQL(t, s, `DROP TRIGGER keep_session`)

	mend := breakAudit(t, s, "write", "logout")
	browser.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
	browser.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
	mend()
}
