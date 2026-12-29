package app_test

import (
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

const newPassword = "another long passphrase"

// bobChange is what an administrator sends to change bob, an administrator
// unless changes says otherwise. A viewer may do nothing once the example is
// removed, and so could not have a token.
func bobChange(changes map[string]any) map[string]any {
	b := newUser("bob", "admin")
	delete(b, "password")
	maps.Copy(b, changes)
	return b
}

// lockOuts are what an administrator does that ends the access of an account.
var lockOuts = []struct {
	name, action string
	act          func(c *apptest.Client, path string)
}{
	{"disabling", "user.update", func(c *apptest.Client, path string) {
		c.Put(http.StatusOK, path, bobChange(map[string]any{"disabled": true}), nil)
	}},
	{"password reset", "user.update", func(c *apptest.Client, path string) {
		c.Put(http.StatusOK, path, bobChange(map[string]any{"password": newPassword}), nil)
	}},
	{"two-factor reset", "user.reset_two_factor", func(c *apptest.Client, path string) {
		c.Want(http.StatusNoContent, "POST", path+"/reset-two-factor", nil, nil)
	}},
	{"deleting", "user.delete", func(c *apptest.Client, path string) {
		c.Want(http.StatusNoContent, "DELETE", path, nil, nil)
	}},
}

// execSQL changes the database behind the server's back.
func execSQL(t *testing.T, s *apptest.Server, query string, args ...any) {
	t.Helper()
	err := s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

type endedEntry struct {
	Details struct {
		AccessEnded     bool `json:"access_ended"`
		TokensRevoked   *int `json:"tokens_revoked"`
		PasswordChanged bool `json:"password_changed"`
	} `json:"details"`
}

func lastEnding(t *testing.T, c *apptest.Client, action string) (e endedEntry) {
	t.Helper()
	var log list[endedEntry]
	c.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=1&action="+action, nil, &log)
	if len(log.Items) == 0 {
		t.Fatalf("no %s event", action)
	}
	return log.Items[0]
}

const myPreferences = "/api/v1/preferences"

// What ends the access of an account revokes its API tokens and nobody
// else's, ends the streams opened with them and says so in the audit log.
func TestAdminActionsRevokeTokens(t *testing.T) {
	t.Parallel()
	const recheck = 50 * time.Millisecond
	for _, ending := range lockOuts {
		for _, secondFactor := range []bool{false, true} {
			if secondFactor && ending.name != "two-factor reset" {
				continue
			}
			name := ending.name
			if secondFactor {
				name += " with a second factor"
			}
			t.Run(name, func(t *testing.T) {
				s := apptest.NewWith(t, func(o *app.Options) { o.StreamRecheck = recheck })
				admin := s.Admin()
				var bob user
				admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
				browser := s.SignIn("bob", apptest.AdminPassword)
				tokens := []*apptest.Client{s.WithToken(browser.Token("*:*")), s.WithToken(browser.Token("*:*"))}
				// One that was revoked before is not counted again.
				gone := issue(t, browser, "*", "*")
				browser.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+gone.ID, nil, nil)
				others := s.WithToken(admin.Token("*:*"))
				if secondFactor {
					execSQL(t, s, `UPDATE users SET totp_enabled = 1 WHERE id = ?`, bob.ID)
				}
				events := readEvents(t, tokens[0])
				next(t, events, "position")

				ending.act(admin, "/api/v1/users/"+bob.ID)

				for _, c := range tokens {
					c.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
				}
				others.Want(http.StatusOK, "GET", myPreferences, nil, nil)
				closed(t, events)
				if e := lastEnding(t, admin, ending.action); !e.Details.AccessEnded || e.Details.TokensRevoked == nil || *e.Details.TokensRevoked != 2 {
					t.Errorf("recorded %+v", e.Details)
				} else if e.Details.PasswordChanged != (ending.name == "password reset") {
					t.Errorf("recorded password_changed %t", e.Details.PasswordChanged)
				}
				if ending.name == "disabling" {
					admin.Put(http.StatusOK, "/api/v1/users/"+bob.ID, bobChange(nil), nil)
					s.SignIn("bob", apptest.AdminPassword)
					for _, c := range tokens {
						c.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
					}
				}
			})
		}
	}
}

// When the tokens cannot be revoked, nothing changes.
func TestAdminActionsNeedTokensRevoked(t *testing.T) {
	t.Parallel()
	for _, ending := range lockOuts {
		t.Run(ending.name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			var bob user
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
			browser := s.SignIn("bob", apptest.AdminPassword)
			token := s.WithToken(browser.Token("*:*"))
			// A use writes to the token's row, so it comes before the trigger.
			token.Want(http.StatusOK, "GET", myPreferences, nil, nil)
			execSQL(t, s, `UPDATE users SET totp_enabled = 1 WHERE id = ?`, bob.ID)
			path := "/api/v1/users/" + bob.ID
			etag := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
			execSQL(t, s, `CREATE TRIGGER keep_tokens BEFORE UPDATE OF revoked_at ON auth_api_tokens BEGIN SELECT RAISE(ABORT, 'no'); END`)

			switch ending.name {
			case "disabling":
				admin.Want(http.StatusInternalServerError, "PUT", path, bobChange(map[string]any{"disabled": true}), nil, http.Header{"If-Match": {etag}})
			case "password reset":
				admin.Want(http.StatusInternalServerError, "PUT", path, bobChange(map[string]any{"password": newPassword}), nil, http.Header{"If-Match": {etag}})
			case "two-factor reset":
				admin.Want(http.StatusInternalServerError, "POST", path+"/reset-two-factor", nil, nil)
			case "deleting":
				admin.Want(http.StatusInternalServerError, "DELETE", path, nil, nil)
			}

			// The same version: nothing about the account was stored.
			if got := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag"); got != etag {
				t.Errorf("the account changed: %s, was %s", got, etag)
			}
			token.Want(http.StatusOK, "GET", myPreferences, nil, nil)
			browser.Want(http.StatusOK, "GET", myPreferences, nil, nil)
			var log list[auditEvent]
			admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action="+ending.action, nil, &log)
			if len(log.Items) != 0 {
				t.Errorf("recorded %+v", log.Items)
			}
		})
	}
}

// Other changes of an account, and a password changed by its owner, leave its
// tokens alone.
func TestOtherChangesKeepTokens(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	browser := s.SignIn("bob", apptest.AdminPassword)
	token := s.WithToken(browser.Token("*:*"))
	path := "/api/v1/users/" + bob.ID
	kept := func() {
		t.Helper()
		token.Want(http.StatusOK, "GET", myPreferences, nil, nil)
	}
	unsaid := func() {
		t.Helper()
		if e := lastEnding(t, admin, "user.update"); e.Details.AccessEnded || e.Details.TokensRevoked != nil {
			t.Errorf("recorded %+v", e.Details)
		}
	}

	admin.Put(http.StatusOK, path, bobChange(map[string]any{"roles": []string{"admin", "viewer"}, "display_name": "Bob"}), nil)
	kept()
	unsaid()
	browser.Want(http.StatusOK, "POST", "/api/v1/auth/password",
		map[string]string{"current_password": apptest.AdminPassword, "new_password": newPassword}, nil)
	kept()

}

// A disabled account can hold tokens that nothing revoked. Enabling it revokes
// them, in the same transaction, and only then.
func TestEnablingRevokesTokens(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	browser := s.SignIn("bob", apptest.AdminPassword)
	token := s.WithToken(browser.Token("*:*"))
	// A use writes to the token's row, so it comes before the trigger.
	token.Want(http.StatusOK, "GET", myPreferences, nil, nil)
	path := "/api/v1/users/" + bob.ID
	// Disabled with its tokens left as they are.
	execSQL(t, s, `UPDATE users SET disabled_at = 1 WHERE id = ?`, bob.ID)
	unrevoked := func() {
		t.Helper()
		var n int
		if err := s.Store.Read().QueryRowContext(t.Context(),
			`SELECT count(*) FROM auth_api_tokens WHERE owner_id = ? AND revoked_at = 0`, bob.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%d tokens are unrevoked, want 1", n)
		}
	}

	// Another change of the disabled account.
	admin.Put(http.StatusOK, path, bobChange(map[string]any{"disabled": true, "display_name": "Robert"}), nil)
	unrevoked()

	// Refused and failed enablings revoke nothing.
	admin.Want(http.StatusPreconditionFailed, "PUT", path, bobChange(nil), nil, http.Header{"If-Match": {`"old"`}})
	unrevoked()
	etag := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	execSQL(t, s, `CREATE TRIGGER keep_tokens BEFORE UPDATE OF revoked_at ON auth_api_tokens BEGIN SELECT RAISE(ABORT, 'no'); END`)
	admin.Want(http.StatusInternalServerError, "PUT", path, bobChange(nil), nil, http.Header{"If-Match": {etag}})
	unrevoked()
	if got := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag"); got != etag {
		t.Errorf("the account changed: %s, was %s", got, etag)
	}
	execSQL(t, s, `DROP TRIGGER keep_tokens`)

	admin.Put(http.StatusOK, path, bobChange(nil), nil)
	token.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
	if e := lastEnding(t, admin, "user.update"); e.Details.AccessEnded || e.Details.TokensRevoked == nil || *e.Details.TokensRevoked != 1 {
		t.Errorf("recorded %+v", e.Details)
	}

	// The account is active now: saving it again keeps its new tokens.
	fresh := s.WithToken(s.SignIn("bob", apptest.AdminPassword).Token("*:*"))
	admin.Put(http.StatusOK, path, bobChange(map[string]any{"display_name": "Bob"}), nil)
	fresh.Want(http.StatusOK, "GET", myPreferences, nil, nil)
	if e := lastEnding(t, admin, "user.update"); e.Details.TokensRevoked != nil {
		t.Errorf("recorded %+v", e.Details)
	}
}

// An administrator who ends their own access with their own token is answered
// as usual, and the token is over.
func TestAdminEndsOwnAccessWithToken(t *testing.T) {
	t.Parallel()
	for _, ending := range lockOuts {
		t.Run(ending.name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			var bob user
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
			token := s.WithToken(s.SignIn("bob", apptest.AdminPassword).Token("*:*"))
			path := "/api/v1/users/" + bob.ID
			ending.act(token, path)
			token.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
			if e := lastEnding(t, admin, ending.action); e.Details.TokensRevoked == nil || *e.Details.TokensRevoked != 1 {
				t.Errorf("recorded %+v", e.Details)
			}
		})
	}
}
