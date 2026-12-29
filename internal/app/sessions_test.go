package app_test

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// What an administrator does to lock someone out of an account ends the
// sessions of that account and their change streams, and no others.
func TestAdminActionsEndSessions(t *testing.T) {
	t.Parallel()
	with := func(k string, v any) map[string]any {
		b := newUser("bob", "viewer")
		delete(b, "password")
		maps.Copy(b, map[string]any{k: v})
		return b
	}
	for name, act := range map[string]func(admin *apptest.Client, path string){
		"two-factor reset": func(admin *apptest.Client, path string) {
			admin.Want(http.StatusNoContent, "POST", path+"/reset-two-factor", nil, nil)
		},
		"password reset": func(admin *apptest.Client, path string) {
			admin.Put(http.StatusOK, path, with("password", "another long passphrase"), nil)
		},
		"disabling": func(admin *apptest.Client, path string) {
			admin.Put(http.StatusOK, path, with("disabled", true), nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			var bob user
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carol", "admin"), nil)
			ended := []*apptest.Client{s.SignIn("bob", apptest.AdminPassword), s.SignIn("bob", apptest.AdminPassword)}
			kept := []*apptest.Client{admin, s.SignIn("carol", apptest.AdminPassword)}
			var gone, open []<-chan string
			for _, c := range ended {
				gone = append(gone, readEvents(t, c))
				next(t, gone[len(gone)-1], "position")
			}
			for _, c := range kept {
				open = append(open, readEvents(t, c))
				next(t, open[len(open)-1], "position")
			}

			act(admin, "/api/v1/users/"+bob.ID)

			for _, c := range ended {
				c.Want(http.StatusUnauthorized, "GET", "/api/v1/preferences", nil, nil)
			}
			for _, events := range gone {
				closed(t, events)
			}
			for _, events := range open {
				next(t, events, "change") // of the action
			}
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("dan", "viewer"), nil)
			for i, c := range kept {
				c.Want(http.StatusOK, "GET", "/api/v1/preferences", nil, nil)
				next(t, open[i], "change")
			}
		})
	}
}

// A reset that cannot end the sessions is not made, and says so.
func TestTwoFactorResetNeedsSessionsEnded(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	browser := s.SignIn("bob", apptest.AdminPassword)
	exec := func(query string, args ...any) {
		t.Helper()
		err := s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
			_, err := tx.ExecContext(t.Context(), query, args...)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE users SET totp_enabled = 1 WHERE id = ?`, bob.ID)
	exec(`CREATE TRIGGER keep_sessions BEFORE UPDATE ON auth_sessions BEGIN SELECT RAISE(ABORT, 'no'); END`)

	path := "/api/v1/users/" + bob.ID
	admin.Want(http.StatusInternalServerError, "POST", path+"/reset-two-factor", nil, nil)

	var got struct {
		TwoFactorEnabled bool `json:"two_factor_enabled"`
	}
	admin.Want(http.StatusOK, "GET", path, nil, &got)
	if !got.TwoFactorEnabled {
		t.Error("two-factor was turned off")
	}
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=user.reset_two_factor", nil, &log)
	if len(log.Items) != 0 {
		t.Error("the reset was recorded")
	}
	browser.Want(http.StatusOK, "GET", "/api/v1/preferences", nil, nil)

	exec(`DROP TRIGGER keep_sessions`)
	admin.Want(http.StatusNoContent, "POST", path+"/reset-two-factor", nil, nil)
	browser.Want(http.StatusUnauthorized, "GET", "/api/v1/preferences", nil, nil)
	if e := lastEvent(t, admin, "user.reset_two_factor"); e.Actor.Name != apptest.AdminName {
		t.Errorf("recorded actor %+v", e.Actor)
	}
}

// Ending a session that has ended already succeeds, and is not recorded again.
func TestEndedSessionIsRecordedOnce(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	bob, other := s.SignIn("bob", apptest.AdminPassword), s.SignIn("bob", apptest.AdminPassword)
	var sessions []struct {
		ID      string `json:"id"`
		Current bool   `json:"current"`
	}
	bob.Want(http.StatusOK, "GET", "/api/v1/auth/sessions", nil, &sessions)
	var target string
	for _, x := range sessions {
		if !x.Current {
			target = x.ID
		}
	}
	for range 2 {
		bob.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/sessions/"+target, nil, nil)
	}
	other.Want(http.StatusUnauthorized, "GET", "/api/v1/preferences", nil, nil)
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=session.revoke", nil, &log)
	if len(log.Items) != 1 || log.Items[0].Target.ID != target {
		t.Errorf("recorded %+v, want one entry for %s", log.Items, target)
	}
}

// An account change needs a session that is still valid.
func TestAccountChangeNeedsValidSession(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	browser := s.SignIn("bob", apptest.AdminPassword)
	const changed = "another long passphrase"

	// The server answers 100 Continue when it starts to read the body, which
	// is after it has accepted the session.
	reading := make(chan struct{})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{Got100Continue: func() { close(reading) }})
	body, send := io.Pipe()
	answer := make(chan *http.Response, 1)
	go func() {
		answer <- browser.Send(ctx, "POST", "/api/v1/auth/password", body,
			http.Header{"Content-Type": {"application/json"}, "Expect": {"100-continue"}})
	}()
	select {
	case <-reading:
	case res := <-answer:
		t.Fatalf("answered %d before the body was sent", res.StatusCode)
	}

	admin.Want(http.StatusNoContent, "POST", "/api/v1/users/"+bob.ID+"/reset-two-factor", nil, nil)
	if _, err := io.Copy(send, strings.NewReader(`{"current_password":"`+apptest.AdminPassword+`","new_password":"`+changed+`"}`)); err != nil {
		t.Fatal(err)
	}
	if err := send.Close(); err != nil {
		t.Fatal(err)
	}
	res := <-answer
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("answered %d, want 401", res.StatusCode)
	}

	s.SignIn("bob", apptest.AdminPassword)
	s.Anonymous().Want(http.StatusUnauthorized, "POST", "/api/v1/auth/login", map[string]string{"username": "bob", "password": changed}, nil)
	if e := lastEvent(t, admin, "password.change"); e.Outcome != "failure" || e.Reason != "account_changed" {
		t.Errorf("recorded %q %q", e.Outcome, e.Reason)
	}
}
