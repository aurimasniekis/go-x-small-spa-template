package app_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

type answered struct {
	status int
	code   string
}

// endBeforeWrite sends a request and runs end after the server has let it in
// and before it can write: end holds the only write connection, which the
// request then waits for. seen gets the transaction after end.
func endBeforeWrite(t *testing.T, s *apptest.Server, send func() *http.Response, end func(*sqlitedb.Tx) error, seen func(*sqlitedb.Tx)) answered {
	t.Helper()
	answer := make(chan answered, 1)
	err := s.Store.DB.Tx(t.Context(), "test.end_access", func(tx *sqlitedb.Tx) error {
		waits := s.Store.Write().Stats().WaitCount
		go func() {
			res := send()
			defer func() { _ = res.Body.Close() }()
			var p problem
			b, _ := io.ReadAll(res.Body)
			_ = json.Unmarshal(b, &p)
			answer <- answered{res.StatusCode, p.Code}
		}()
		apptest.Eventually(t, "a request waiting to write", func() bool {
			if len(answer) != 0 {
				got := <-answer
				t.Fatalf("answered before it could write: %+v", got)
			}
			return s.Store.Write().Stats().WaitCount > waits
		})
		if err := end(tx); err != nil {
			return err
		}
		seen(tx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-answer:
		return got
	case <-time.After(30 * time.Second):
		t.Fatal("no answer")
		return answered{}
	}
}

// storedData is what the changes of these tests would alter.
func storedData(t *testing.T, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) string {
	t.Helper()
	var out string
	err := q.QueryRowContext(t.Context(), `SELECT json_array(
		(SELECT json_group_array(json_array(username, display_name, password_hash, disabled_at, totp_enabled, updated_at)) FROM users),
		(SELECT json_group_array(json_array(user_id, role)) FROM user_roles),
		(SELECT json_group_array(json_array(section, value)) FROM settings),
		(SELECT json_group_array(name) FROM webhooks),
		(SELECT json_group_array(value) FROM user_preferences))`).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// caller is an administrator of their own, signed in or with an API token.
type caller struct {
	s *apptest.Server
	// admin stays an administrator, to look at what happened.
	admin, client *apptest.Client
	id, bob       string
	backups       string
}

func newCaller(t *testing.T, withToken bool) *caller {
	t.Helper()
	var dir string
	s := apptest.New(t, func(c *config.Config) { dir = c.BackupDir() })
	c := &caller{s: s, admin: s.Admin(), backups: dir}
	var carol, bob user
	c.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carol", "admin"), &carol)
	c.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	c.id, c.bob = carol.ID, bob.ID
	c.client = s.SignIn("carol", apptest.AdminPassword)
	if withToken {
		c.client = s.WithToken(issue(t, c.client, "*", "*").Token)
		// The first use of a token is recorded, which writes too.
		c.client.Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
	}
	return c
}

// change is one change that an administrator asks for. prepare reads and sets
// up what it needs and returns the request.
type change struct {
	name, action string
	status       int // when it is allowed
	// signedIn marks a change of the caller's own that needs no permission.
	signedIn bool
	// tokens marks a change only an API token can ask for.
	tokens  bool
	prepare func(*testing.T, *caller) func() *http.Response
}

func request(c *caller, method, path string, body any, header http.Header) func() *http.Response {
	return func() *http.Response { return c.client.Do(context.Background(), method, path, body, header) }
}

func replace(t *testing.T, c *caller, path string, body any) func() *http.Response {
	t.Helper()
	etag := c.client.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	return request(c, "PUT", path, body, http.Header{"If-Match": {etag}})
}

func changes() []change {
	return []change{
		{name: "create user", action: "user.create", status: http.StatusCreated, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "POST", "/api/v1/users", newUser("dave", "admin"), nil)
		}},
		{name: "change roles", action: "user.update", status: http.StatusOK, prepare: func(t *testing.T, c *caller) func() *http.Response {
			return replace(t, c, "/api/v1/users/"+c.bob, map[string]any{"username": "bob", "roles": []string{"admin"}})
		}},
		{name: "delete user", action: "user.delete", status: http.StatusNoContent, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "DELETE", "/api/v1/users/"+c.bob, nil, nil)
		}},
		{name: "reset two-factor", action: "user.reset_two_factor", status: http.StatusNoContent, prepare: func(t *testing.T, c *caller) func() *http.Response {
			if _, err := c.s.Store.Write().ExecContext(t.Context(), "UPDATE users SET totp_enabled = 1 WHERE id = ?", c.bob); err != nil {
				t.Fatal(err)
			}
			return request(c, "POST", "/api/v1/users/"+c.bob+"/reset-two-factor", nil, nil)
		}},
		{name: "settings", action: "settings.update", status: http.StatusOK, prepare: func(t *testing.T, c *caller) func() *http.Response {
			return replace(t, c, "/api/v1/settings/retention", map[string]any{"audit_days": 7, "deliveries_days": 7, "mcp_days": 7})
		}},
		{name: "webhook", action: "webhook.create", status: http.StatusCreated, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "POST", "/api/v1/webhooks", map[string]any{"name": "hook", "url": "https://hooks.example.com/a", "enabled": true, "event_types": []string{}}, nil)
		}},
		{name: "terraform", action: "settings.update", status: http.StatusOK, tokens: true, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "POST", "/terralink/v1/links/"+c.s.Link().ID()+"/resources/settings/create", map[string]any{
				"protocol": "1", "contract": c.s.Link().Contract(),
				"planned": map[string]any{"section": "general", "values": `{"instance_name":"Terraform"}`},
			}, nil)
		}},
		// example:begin
		{name: "resource", action: "resource.create", status: http.StatusCreated, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "POST", "/api/v1/resources", map[string]any{"name": "One", "enabled": true}, nil)
		}},
		// example:end
		{name: "preferences", action: "user.preferences", status: http.StatusOK, signedIn: true, prepare: func(_ *testing.T, c *caller) func() *http.Response {
			return request(c, "PUT", "/api/v1/preferences", map[string]any{"value": map[string]any{"theme": "dark"}}, nil)
		}},
		{name: "start job", action: "job.run", status: http.StatusAccepted, prepare: func(t *testing.T, c *caller) func() *http.Response {
			c.s.Work()
			var jobs list[struct {
				Name    string `json:"name"`
				Running bool   `json:"running"`
				Runs    int    `json:"runs"`
			}]
			c.client.Want(http.StatusOK, "GET", "/api/v1/jobs", nil, &jobs)
			return request(c, "POST", "/api/v1/jobs/"+jobs.Items[0].Name+"/run", nil, nil)
		}},
		{name: "clean up backups", action: "storage.cleanup", status: http.StatusOK, prepare: func(t *testing.T, c *caller) func() *http.Response {
			if err := os.MkdirAll(c.backups, 0o700); err != nil {
				t.Fatal(err)
			}
			for i, name := range []string{"old.db", "new.db"} {
				path := filepath.Join(c.backups, name)
				if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
				at := time.Now().Add(time.Duration(i-48) * time.Hour)
				if err := os.Chtimes(path, at, at); err != nil {
					t.Fatal(err)
				}
			}
			return request(c, "POST", "/api/v1/storage/backups/cleanup", map[string]any{"older_than_days": 1, "dry_run": false}, nil)
		}},
	}
}

type ending struct {
	name string
	// token says which caller it applies to; a session otherwise.
	token  bool
	reason string
	status int
	end    func(context.Context, *caller, *sqlitedb.Tx) error
}

func endings() []ending {
	signOut := func(ctx context.Context, c *caller, tx *sqlitedb.Tx) error {
		_, err := app.Sessions(c.s.App).RevokeUserTx(ctx, tx, c.id, "", "test")
		return err
	}
	exec := func(query string) func(context.Context, *caller, *sqlitedb.Tx) error {
		return func(ctx context.Context, c *caller, tx *sqlitedb.Tx) error {
			_, err := tx.ExecContext(ctx, query, c.id)
			return err
		}
	}
	disable, demote := exec("UPDATE users SET disabled_at = 1 WHERE id = ?"), exec("UPDATE user_roles SET role = 'viewer' WHERE user_id = ?")
	revoke := func(ctx context.Context, c *caller, tx *sqlitedb.Tx) error {
		tokens := sqlstore.Tokens[webapi.TokenScope](c.s.Store.DB)
		list, err := tokens.ListTx(ctx, tx, token.Filter{OwnerID: c.id})
		for _, t := range list {
			if err == nil {
				err = tokens.RevokeTx(ctx, tx, t.ID, time.Now())
			}
		}
		return err
	}
	const ended, removed = "access_ended", "permission_removed"
	return []ending{
		// A reset of the second factor ends the sessions.
		{name: "sessions ended", reason: ended, status: http.StatusUnauthorized, end: signOut},
		{name: "disabled", reason: ended, status: http.StatusUnauthorized, end: disable},
		{name: "role removed", reason: removed, status: http.StatusForbidden, end: demote},
		{name: "token revoked", token: true, reason: ended, status: http.StatusUnauthorized, end: revoke},
		{name: "owner disabled", token: true, reason: ended, status: http.StatusUnauthorized, end: disable},
		{name: "owner's role removed", token: true, reason: removed, status: http.StatusForbidden, end: demote},
	}
}

// A change is stored only while its caller may make it: it is asked again in
// the transaction that writes.
func TestChangeNeedsCallerAtWrite(t *testing.T) {
	t.Parallel()
	for _, ch := range changes() {
		for _, e := range endings() {
			if ch.tokens && !e.token {
				continue
			}
			t.Run(ch.name+"/"+e.name, func(t *testing.T) {
				t.Parallel()
				c := newCaller(t, e.token)
				send := ch.prepare(t, c)
				var before string
				got := endBeforeWrite(t, c.s, send,
					func(tx *sqlitedb.Tx) error { return e.end(t.Context(), c, tx) },
					func(tx *sqlitedb.Tx) { before = storedData(t, tx) })

				if ch.signedIn && e.reason == "permission_removed" {
					if got.status != ch.status {
						t.Errorf("answered %+v", got)
					}
					return
				}
				code := map[int]string{http.StatusUnauthorized: "unauthenticated", http.StatusForbidden: "forbidden"}[e.status]
				if ch.tokens {
					code = "" // Terraform is answered in its own protocol
				}
				if got != (answered{e.status, code}) {
					t.Errorf("answered %+v, want %d %s", got, e.status, code)
				}
				if now := storedData(t, c.s.Store.Read()); now != before {
					t.Errorf("stored %s, was %s", now, before)
				}
				if ch.action == "storage.cleanup" {
					if _, err := os.Stat(filepath.Join(c.backups, "old.db")); err != nil {
						t.Error(err)
					}
				}
				var log list[auditEvent]
				c.admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action="+ch.action+"&actor_id="+c.id, nil, &log)
				if len(log.Items) != 1 {
					t.Fatalf("events: %+v", log.Items)
				}
				via := "session"
				if e.token {
					via = "token"
				}
				if ev := log.Items[0]; ev.Outcome != "denied" || ev.Reason != e.reason || ev.Actor.Via != via {
					t.Errorf("recorded %q %q by %q", ev.Outcome, ev.Reason, ev.Actor.Via)
				}
			})
		}
	}
}

// A change whose caller stays allowed is stored, also while others write.
func TestChangeOfAllowedCaller(t *testing.T) {
	t.Parallel()
	for _, ch := range changes() {
		for _, withToken := range []bool{false, true} {
			if ch.tokens && !withToken {
				continue
			}
			t.Run(ch.name+map[bool]string{false: "/session", true: "/token"}[withToken], func(t *testing.T) {
				t.Parallel()
				c := newCaller(t, withToken)
				got := endBeforeWrite(t, c.s, ch.prepare(t, c), func(*sqlitedb.Tx) error { return nil }, func(*sqlitedb.Tx) {})
				if got.status != ch.status {
					t.Errorf("answered %+v, want %d", got, ch.status)
				}
			})
		}
	}
}

// An administrator who changes their own account is answered for what they
// did, and the next request finds the new state.
func TestAdministratorChangesOwnAccount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		body          map[string]any
		status, after int
	}{
		{"password", map[string]any{"username": "carol", "roles": []string{"admin"}, "password": "another long passphrase"}, http.StatusOK, http.StatusUnauthorized},
		{"roles", map[string]any{"username": "carol", "roles": []string{"viewer"}}, http.StatusForbidden, http.StatusOK},
		{"more roles", map[string]any{"username": "carol", "roles": []string{"admin", "viewer"}}, http.StatusForbidden, http.StatusOK},
		{"name", map[string]any{"username": "carol", "display_name": "Carol", "roles": []string{"admin"}}, http.StatusOK, http.StatusOK},
		{"disabled", map[string]any{"username": "carol", "roles": []string{"admin"}, "disabled": true}, http.StatusOK, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCaller(t, false)
			c.client.Put(tc.status, "/api/v1/users/"+c.id, tc.body, nil)
			c.client.Want(tc.after, "GET", "/api/v1/users", nil, nil)
		})
	}
}

// A request with a caller cannot write when nothing can confirm the caller,
// or when nothing said what the change needs.
func TestChangeFailsClosed(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	raw := issue(t, s.Admin(), "*", "*").Token
	for name, wrap := range map[string]func(http.Handler) http.Handler{
		"no way to confirm": app.OnlyAuthenticate(s.App),
		"nothing required":  app.Authenticate(s.App),
	} {
		t.Run(name, func(t *testing.T) {
			ran := false
			var err error
			h := wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				if name == "no way to confirm" {
					ctx = store.Require(ctx)
				}
				err = s.Store.Tx(ctx, "test.write", func(*sqlitedb.Tx) error {
					ran = true
					return nil
				})
			}))
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
			r.Header.Set("Authorization", "Bearer "+raw)
			h.ServeHTTP(httptest.NewRecorder(), r)
			if err == nil || ran {
				t.Errorf("wrote %v, error %v", ran, err)
			}
		})
	}
}
