package app_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

type user struct {
	ID       string   `json:"id"`
	Username string   `json:"username"`
	Roles    []string `json:"roles"`
}

type problem struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
	Errors []struct {
		Field   string `json:"field"`
		Message string `json:"message"`
	} `json:"errors"`
}

type list[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next_cursor"`
}

func newUser(name string, roles ...string) map[string]any {
	return map[string]any{"username": name, "roles": roles, "password": apptest.AdminPassword}
}

func TestAccessRules(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	for _, path := range []string{"/api/v1/users", "/api/v1/changes", "/api/v1/features", "/api/v1/access", "/api/v1/preferences", "/metrics"} {
		s.Anonymous().Want(http.StatusUnauthorized, "GET", path, nil, nil)
	}
	s.Anonymous().Want(http.StatusOK, "GET", "/healthz", nil, nil)
	admin.WithoutCSRF().Want(http.StatusForbidden, "POST", "/api/v1/users", newUser("mallory", "admin"), nil)

	var v user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("Vera", "viewer"), &v)
	if v.Username != "vera" {
		t.Errorf("username stored as %q", v.Username)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("ed", "editor"), nil)
	viewer, editor := s.SignIn("vera", apptest.AdminPassword), s.SignIn("ed", apptest.AdminPassword)
	viewer.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	for _, path := range []string{"/users", "/audit-events", "/jobs", "/storage", "/mcp-tools", "/webhooks", "/settings/general", "/health"} {
		viewer.Want(http.StatusForbidden, "GET", "/api/v1"+path, nil, nil)
		admin.Want(http.StatusOK, "GET", "/api/v1"+path, nil, nil)
	}
	viewer.Want(http.StatusForbidden, "GET", "/metrics", nil, nil)
	editor.Want(http.StatusOK, "GET", "/api/v1/health", nil, nil)
	editor.Want(http.StatusForbidden, "GET", "/api/v1/users", nil, nil)

	var access struct {
		Roles []struct {
			ID          string   `json:"id"`
			Permissions []string `json:"permissions"`
		} `json:"roles"`
		Permissions []struct{ ID, Label string } `json:"permissions"`
	}
	viewer.Want(http.StatusOK, "GET", "/api/v1/access", nil, &access)
	if len(access.Roles) != 3 || access.Roles[0].ID != "viewer" || access.Roles[2].ID != "admin" {
		t.Errorf("roles, weakest first: %+v", access.Roles)
	}
	for _, p := range access.Permissions {
		if p.Label == "" || !strings.Contains(p.ID, ":") {
			t.Errorf("permission %+v", p)
		}
	}
	// A disabled account's session ends at once.
	admin.Put(http.StatusOK, "/api/v1/users/"+v.ID, map[string]any{"username": "vera", "roles": []string{"viewer"}, "disabled": true}, nil)
	viewer.Want(http.StatusUnauthorized, "GET", "/api/v1/version", nil, nil)
}

func TestLastAdministratorStays(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var users list[user]
	admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
	path := "/api/v1/users/" + users.Items[0].ID
	demoted := identity.UserInput{Username: "admin", Roles: []rbac.Role{identity.RoleViewer}}
	// Nobody changes their own roles, and nobody is left who could do it for them.
	admin.Put(http.StatusForbidden, path, map[string]any{"username": "admin", "roles": demoted.Roles}, nil)
	admin.Put(http.StatusConflict, path, map[string]any{"username": "admin", "roles": []string{"admin"}, "disabled": true}, nil)
	admin.Want(http.StatusConflict, "DELETE", path, nil, nil)
	// The server's own work is held to the same.
	_, err := s.Users.Update(store.System(t.Context(), "test"), users.Items[0].ID, demoted, func(identity.User) error { return nil })
	if apperr.CodeOf(err) != apperr.CodeConflict {
		t.Errorf("the server took the role from the last administrator: %v", err)
	}
	admin.Want(http.StatusOK, "GET", path, nil, nil)
}

func TestUpdateNeedsCurrentVersion(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var u user
	etag := admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &u).Get("ETag")
	path, change := "/api/v1/users/"+u.ID, map[string]any{"username": "bob", "roles": []string{"editor"}}
	admin.Want(http.StatusPreconditionRequired, "PUT", path, change, nil)
	admin.Want(http.StatusOK, "PUT", path, change, &u, http.Header{"If-Match": {etag}})
	if len(u.Roles) != 1 || u.Roles[0] != "editor" {
		t.Errorf("roles after the update: %v", u.Roles)
	}
	admin.Want(http.StatusPreconditionFailed, "PUT", path, change, nil, http.Header{"If-Match": {etag}})
}

func TestAPIToken(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	raw := s.Admin().Token("audit:read")
	c := s.WithToken(raw)
	c.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	c.Want(http.StatusOK, "GET", "/api/v1/audit-events", nil, nil)
	c.Want(http.StatusForbidden, "GET", "/api/v1/users", nil, nil) // the owner may, the token may not
	s.WithToken(raw+"x").Want(http.StatusUnauthorized, "GET", "/api/v1/version", nil, nil)

	// Turning tokens off refuses those that exist.
	s.Reconfigure(func(c *config.Config) {
		c.Features.APITokens, c.Features.MCP, c.Features.TerraLink = false, false, false
	})
	s.WithToken(raw).Want(http.StatusUnauthorized, "GET", "/api/v1/version", nil, nil)
	s.Admin().Want(http.StatusNotFound, "GET", "/api/v1/auth/tokens", nil, nil)
}

func TestPreferences(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), nil)
	viewer := s.SignIn("vera", apptest.AdminPassword)
	type prefs struct {
		Value map[string]any `json:"value"`
	}
	admin.Want(http.StatusOK, "PUT", "/api/v1/preferences", prefs{map[string]any{"theme": "dark"}}, nil)
	var a, v prefs
	admin.Want(http.StatusOK, "GET", "/api/v1/preferences", nil, &a)
	viewer.Want(http.StatusOK, "GET", "/api/v1/preferences", nil, &v)
	if a.Value["theme"] != "dark" || v.Value == nil || len(v.Value) != 0 {
		t.Errorf("preferences: admin %v, viewer %v", a, v)
	}
	admin.Want(http.StatusUnprocessableEntity, "PUT", "/api/v1/preferences", prefs{map[string]any{"x": strings.Repeat("x", 70_000)}}, nil)
}

// Unknown paths of the API are problems; those of the interface are its page.
func TestUnknownPaths(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, func(c *config.Config) { c.Features = config.Features{} })
	admin := s.Admin()
	for _, path := range []string{"/api", "/api/", "/api/v2/users", "/api/v1/nothing", "/api/v1/auth/nothing", "/api/v1/users", "/mcp", "/mcp/x", "/terralink/v1/x", "/.well-known/terralink", "/metrics"} {
		for name, c := range map[string]*apptest.Client{"anonymous": s.Anonymous(), "admin": admin} {
			for _, method := range []string{"GET", "POST"} {
				res := c.Do(t.Context(), method, path, nil, http.Header{"Accept": {"text/html"}})
				b, _ := io.ReadAll(res.Body)
				_ = res.Body.Close()
				refused := name == "anonymous" && res.StatusCode == http.StatusUnauthorized
				if res.StatusCode != http.StatusNotFound && !refused || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/problem+json") {
					t.Errorf("%s %s as %s: %d %s %s", method, path, name, res.StatusCode, res.Header.Get("Content-Type"), b)
				}
			}
		}
	}
	// The interface answers everything else: its page, or that it is not built.
	res := s.Anonymous().Do(t.Context(), "GET", "/users/42", nil, http.Header{"Accept": {"text/html"}})
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("the interface: %d %v", res.StatusCode, res.Header)
	}
}

type auditEvent struct {
	Seq     int64  `json:"seq"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
	Actor   struct {
		Name string `json:"name"`
		Via  string `json:"via"`
		Run  string `json:"run"`
	} `json:"actor"`
	Target struct {
		ID string `json:"id"`
	} `json:"target"`
	Details map[string]any `json:"details"`
	Meta    struct {
		Via       string `json:"via"`
		IP        string `json:"ip"`
		RequestID string `json:"request_id"`
		UserAgent string `json:"user_agent"`
	} `json:"meta"`
}

func TestAuditLog(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	for i := range 7 {
		admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(fmt.Sprintf("user%d", i), "viewer"), nil)
	}
	var all list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=200", nil, &all)
	if n := len(all.Items); n < 8 || all.Items[0].Action != "user.create" || all.Items[0].Actor.Name != apptest.AdminName || all.Items[0].Meta.IP != "127.0.0.1" {
		t.Fatalf("unexpected audit log: %+v", all.Items)
	}
	var got []int64
	for cursor := ""; ; {
		var p list[auditEvent]
		admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=2&cursor="+cursor, nil, &p)
		for _, e := range p.Items {
			got = append(got, e.Seq)
		}
		if cursor = p.Next; cursor == "" {
			break
		}
	}
	if len(got) != len(all.Items) {
		t.Fatalf("paging gave %v, the whole log has %d events", got, len(all.Items))
	}
	for i, e := range all.Items {
		if got[i] != e.Seq {
			t.Fatalf("paging gave %v, want %+v", got, all.Items)
		}
	}
	admin.Want(http.StatusUnprocessableEntity, "GET", "/api/v1/audit-events?cursor=nonsense", nil, nil)
	var res struct {
		OK bool `json:"ok"`
	}
	if admin.Want(http.StatusOK, "POST", "/api/v1/audit-events/verify", nil, &res); !res.OK {
		t.Error("the audit log does not verify")
	}
	// No password, hash or token gets into it.
	admin.Token("*:*")
	body := s.Admin().Do(t.Context(), "GET", "/api/v1/audit-events?limit=200", nil, nil)
	b, _ := io.ReadAll(body.Body)
	_ = body.Body.Close()
	for _, secret := range []string{apptest.AdminPassword, "$argon2", config.Ident() + "_at_"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the audit log contains %q", secret)
		}
	}
	if _, err := s.Store.Write().ExecContext(t.Context(), `UPDATE audit_events SET actor_name = 'nobody' WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	if admin.Want(http.StatusOK, "POST", "/api/v1/audit-events/verify", nil, &res); res.OK {
		t.Error("a changed audit log verifies")
	}
}
