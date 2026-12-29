package app_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// fieldRefused wants a new user to be refused because of one field.
func fieldRefused(t *testing.T, c *apptest.Client, body map[string]any, field string) {
	t.Helper()
	var p problem
	c.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/users", body, &p)
	if len(p.Errors) != 1 || p.Errors[0].Field != field || p.Errors[0].Message == "" {
		t.Errorf("refused with %+v, want the field %s", p, field)
	}
}

// userEntries returns the audit log's entries about users, newest first.
func userEntries(t *testing.T, c *apptest.Client, targetID string) (entries []auditEvent) {
	t.Helper()
	var log list[auditEvent]
	c.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=200&target_kind=user&target_id="+targetID, nil, &log)
	for _, e := range log.Items {
		if strings.HasPrefix(e.Action, "user.") {
			entries = append(entries, e)
		}
	}
	return entries
}

// A refusal names the field of the form that has to change.
func TestUserErrorsNameTheirField(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	with := func(key string, value any) map[string]any {
		in := newUser("bob", "viewer")
		in[key] = value
		return in
	}
	for _, tc := range []struct {
		field string
		in    map[string]any
	}{
		{"username", with("username", "b")},
		{"username", with("username", "bob smith")},
		{"roles", with("roles", []string{"viewer", "captain"})},
		{"password", with("password", "short")},
		{"password", with("password", "with a \x00 character in it")},
	} {
		fieldRefused(t, admin, tc.in, tc.field)
	}

	var bob identity.User
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	path := "/api/v1/users/" + bob.ID
	for field, change := range map[string]map[string]any{
		"username": {"username": "b", "roles": []string{"viewer"}},
		"roles":    {"username": "bob", "roles": []string{"captain"}},
		"password": {"username": "bob", "roles": []string{"viewer"}, "password": "short"},
	} {
		var p problem
		admin.Put(http.StatusUnprocessableEntity, path, change, &p)
		if len(p.Errors) != 1 || p.Errors[0].Field != field {
			t.Errorf("changing %s: %+v", field, p)
		}
	}

	var p problem
	admin.Want(http.StatusConflict, "POST", "/api/v1/users", newUser("Bob", "viewer"), &p)
	if p.Code != "already_exists" || !strings.Contains(p.Detail, "bob") {
		t.Errorf("a taken name: %+v", p)
	}
	admin.Want(http.StatusNotFound, "GET", "/api/v1/users/usr_nobody", nil, nil)
	admin.Want(http.StatusNotFound, "PUT", "/api/v1/users/usr_nobody", newUser("bob", "viewer"), nil, http.Header{"If-Match": {"*"}})
	admin.Want(http.StatusNotFound, "DELETE", "/api/v1/users/usr_nobody", nil, nil)
	admin.Want(http.StatusNotFound, "POST", "/api/v1/users/usr_nobody/reset-two-factor", nil, nil)
}

// An account created as disabled is stored so by one change, with one entry in
// the audit log and in the change feed.
func TestAccountCreatedDisabledIsOneChange(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	before := latest(t, s)
	in := newUser("dora", "admin")
	in["disabled"] = true
	var dora identity.User
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", in, &dora)

	if got := since(t, s, before); len(got) != 1 || got[0].Type != "user" || got[0].ID != dora.ID {
		t.Errorf("the change feed has %+v", got)
	}
	entries := userEntries(t, admin, dora.ID)
	if len(entries) != 1 || entries[0].Action != "user.create" {
		t.Errorf("the audit log has %+v", entries)
	}
	if got := column(t, s, "SELECT version || ' ' || (disabled_at = created_at) FROM users WHERE id = '"+dora.ID+"'"); got[0] != "1 1" {
		t.Errorf("stored version and state %q", got)
	}
	if roles, err := s.Users.RolesNow(t.Context(), dora.ID); err != nil || len(roles) != 0 {
		t.Errorf("a disabled account holds %v, %v", roles, err)
	}

	admin.Put(http.StatusOK, "/api/v1/users/"+dora.ID, map[string]any{"username": "dora", "roles": []string{"admin"}}, nil)
	s.SignIn("dora", apptest.AdminPassword).Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
}

// Saving an account as it is stored is no change.
func TestSavingNothingNewIsNotRecorded(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob identity.User
	etag := admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob).Get("ETag")
	before := latest(t, s)
	path := "/api/v1/users/" + bob.ID
	got := admin.Want(http.StatusOK, "PUT", path, map[string]any{"username": "bob", "roles": []string{"viewer"}}, nil,
		http.Header{"If-Match": {etag}}).Get("ETag")
	if got != etag {
		t.Errorf("the entity tag went from %s to %s", etag, got)
	}
	if changes := since(t, s, before); len(changes) != 0 {
		t.Errorf("the change feed has %+v", changes)
	}
	if entries := userEntries(t, admin, bob.ID); len(entries) != 1 {
		t.Errorf("the audit log has %+v", entries)
	}
}

// What the sign-in API records is not recorded again as a change by an
// administrator.
func TestSignInChangesAreRecordedOnce(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	s := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
	admin := s.Admin()
	if _, end := signInSSO(t, s, idp); end.Path != "/users" {
		t.Fatalf("ended at %s", end)
	}
	id := column(t, s, "SELECT user_id FROM user_identities")[0]
	if entries := userEntries(t, admin, id); len(entries) != 1 || entries[0].Action != "user.signup" {
		t.Errorf("a sign-up is recorded as %+v", entries)
	}

	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	a := &account{t: t, s: s, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
	a.browser.Want(http.StatusOK, "POST", "/api/v1/auth/password",
		map[string]string{"current_password": apptest.AdminPassword, "new_password": newPassword}, nil)
	a.browser.Renewed()
	a.enable()
	if entries := userEntries(t, admin, bob.ID); len(entries) != 1 || entries[0].Action != "user.create" {
		t.Errorf("a user's own changes are recorded as %+v", entries)
	}
}

// A name from single sign-on can have 200 characters of any length in bytes,
// and the account can be changed like any other.
func TestLongDisplayName(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t)
	long := strings.Repeat("ž", 200)
	idp.ModifyClaims(func(c map[string]any) { c["name"], c["preferred_username"] = long, "zoe" })
	s := ssoServer(t, idp, func(o *config.OIDC) { o.Provisioning = config.ProvisionJIT })
	if _, end := signInSSO(t, s, idp); end.Path != "/users" {
		t.Fatalf("ended at %s", end)
	}
	admin := s.Admin()
	id := column(t, s, "SELECT user_id FROM user_identities")[0]
	var saved identity.User
	for _, change := range []map[string]any{{"roles": []string{"editor"}}, {"disabled": true}} {
		in := map[string]any{"username": "zoe", "display_name": long, "roles": []string{"editor"}}
		maps.Copy(in, change)
		admin.Put(http.StatusOK, "/api/v1/users/"+id, in, &saved)
	}
	if saved.DisplayName != long || !saved.Disabled || !slices.Equal(saved.Roles, []rbac.Role{"editor"}) {
		t.Errorf("saved %+v", saved)
	}
	admin.Put(http.StatusUnprocessableEntity, "/api/v1/users/"+id, map[string]any{"username": "zoe", "display_name": long + "ž", "roles": []string{"editor"}}, nil)
}

// go-x lists accounts by the page. All of them are listed, by name.
func TestManyUsersAreListed(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	const added = 2100
	exec(t, s, fmt.Sprintf(`WITH n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO users (id, username, display_name, password_hash, disabled_at, created_at, updated_at)
		SELECT printf('usr_%%05d', i), printf('user%%05d', i), '', '', 0, 1, 1 FROM n`, added))
	var users list[user]
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
	names := make([]string, 0, len(users.Items))
	for _, u := range users.Items {
		names = append(names, u.Username)
	}
	if len(names) != added+1 || !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Errorf("%d users are listed, want %d, each once and by name", len(names), added+1)
	}
}

// What an update is based on is compared in its transaction. A deletion is
// based on nothing, so a change just before does not stop it.
func TestAccountChangesWhileAnotherIsMade(t *testing.T) {
	t.Parallel()
	exec := func(query string) func(context.Context, *caller, *sqlitedb.Tx) error {
		return func(ctx context.Context, c *caller, tx *sqlitedb.Tx) error {
			_, err := tx.ExecContext(ctx, query, c.bob)
			return err
		}
	}
	rename := exec("UPDATE users SET display_name = 'Robert', updated_at = updated_at + 1, version = version + 1 WHERE id = ?")
	for _, tc := range []struct {
		name, change string
		meanwhile    func(context.Context, *caller, *sqlitedb.Tx) error
		status       int
	}{
		{"update after another", "change roles", rename, http.StatusPreconditionFailed},
		// The person does this alone, and it leaves the version as it is.
		{"update after two-factor", "change roles", exec("UPDATE users SET totp_enabled = 1 WHERE id = ?"), http.StatusPreconditionFailed},
		{"update of a deleted account", "change roles", exec("DELETE FROM users WHERE id = ?"), http.StatusNotFound},
		{"delete after an update", "delete user", rename, http.StatusNoContent},
		{"reset after an update", "reset two-factor", rename, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newCaller(t, false)
			all := changes()
			ch := all[slices.IndexFunc(all, func(ch change) bool { return ch.name == tc.change })]
			got := endBeforeWrite(t, c.s, ch.prepare(t, c),
				func(tx *sqlitedb.Tx) error { return tc.meanwhile(t.Context(), c, tx) }, func(*sqlitedb.Tx) {})
			if got.status != tc.status {
				t.Errorf("answered %+v, want %d", got, tc.status)
			}
		})
	}
}

// Saves of one account that does not ask for a version, and its deletion, take
// turns: none is refused because of another.
func TestSavesAtOnceDoNotConflict(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	path, header := "/api/v1/users/"+bob.ID, http.Header{"If-Match": {"*"}}

	var all sync.WaitGroup
	send := func(method string, body any, want ...int) {
		all.Go(func() {
			res := admin.Do(context.Background(), method, path, body, header)
			_ = res.Body.Close()
			if !slices.Contains(want, res.StatusCode) {
				t.Errorf("%s: answered %s, want %v", method, res.Status, want)
			}
		})
	}
	for i := range 24 {
		if i == 16 {
			send("DELETE", nil, http.StatusNoContent)
		}
		// With a password, which is hashed before the change is stored.
		send("PUT", map[string]any{"username": "bob", "roles": []string{"viewer"}, "display_name": fmt.Sprint("Bob ", i),
			"password": newPassword}, http.StatusOK, http.StatusNotFound)
	}
	all.Wait()
}

// userChanges are all changes of accounts, made by c to the user with the ID.
// allowed is the status of each when it is made.
var userChanges = []struct {
	name    string
	allowed int
	send    func(c *apptest.Client, id string, header http.Header) *http.Response
}{
	{"create", http.StatusCreated, func(c *apptest.Client, _ string, _ http.Header) *http.Response {
		return c.Do(context.Background(), "POST", "/api/v1/users", newUser("eve", "viewer"), nil)
	}},
	{"update", http.StatusOK, func(c *apptest.Client, id string, h http.Header) *http.Response {
		return c.Do(context.Background(), "PUT", "/api/v1/users/"+id, map[string]any{"username": "changed", "roles": []string{"viewer"}}, h)
	}},
	{"password", http.StatusOK, func(c *apptest.Client, id string, h http.Header) *http.Response {
		return c.Do(context.Background(), "PUT", "/api/v1/users/"+id, map[string]any{"username": "changed", "roles": []string{"viewer"}, "password": newPassword}, h)
	}},
	{"reset two-factor", http.StatusNoContent, func(c *apptest.Client, id string, _ http.Header) *http.Response {
		return c.Do(context.Background(), "POST", "/api/v1/users/"+id+"/reset-two-factor", nil, nil)
	}},
	{"delete", http.StatusNoContent, func(c *apptest.Client, id string, _ http.Header) *http.Response {
		return c.Do(context.Background(), "DELETE", "/api/v1/users/"+id, nil, nil)
	}},
}

// tryUserChanges makes every change of userChanges with c and wants the status,
// or the usual one when it is 0. A refused one must leave the user as it was.
func tryUserChanges(t *testing.T, admin, c *apptest.Client, id string, status int) {
	t.Helper()
	for _, ch := range userChanges {
		etag := admin.Want(http.StatusOK, "GET", "/api/v1/users/"+id, nil, nil).Get("ETag")
		res := ch.send(c, id, http.Header{"If-Match": {etag}})
		_ = res.Body.Close()
		want := status
		if want == 0 {
			want = ch.allowed
		}
		if res.StatusCode != want {
			t.Errorf("%s: answered %s, want %d", ch.name, res.Status, want)
		}
		if status == 0 {
			continue
		}
		if now := admin.Want(http.StatusOK, "GET", "/api/v1/users/"+id, nil, nil).Get("ETag"); now != etag {
			t.Errorf("%s: refused, but the user changed", ch.name)
		}
	}
}

// productServer is a server with an operation of a product that needs another
// permission and adds a user. before runs first in it.
func productServer(t *testing.T, before func(ctx context.Context, s *apptest.Server)) *apptest.Server {
	t.Helper()
	var s *apptest.Server
	s = apptest.NewWith(t, func(o *app.Options) {
		app.AddOperations(o, func(ops *httpapi.Operations) {
			httpapi.Add(ops, huma.Operation{OperationID: "invite", Method: http.MethodPost, Path: "/invite", DefaultStatus: http.StatusNoContent},
				httpapi.Can(identity.AuditRead), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
					before(ctx, s)
					_, err := s.Users.Create(ctx, identity.UserInput{Username: "guest", Roles: []rbac.Role{identity.RoleViewer}, Password: apptest.AdminPassword})
					return nil, err
				})
		})
	})
	return s
}

// An API token that is not for managing users changes none, whoever owns it and
// whatever operation it is sent to.
func TestTokenWithoutPermissionChangesNoUsers(t *testing.T) {
	t.Parallel()
	s := productServer(t, func(context.Context, *apptest.Server) {})
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	limited, full := s.WithToken(admin.Token("audit:read")), s.WithToken(admin.Token("audit:read", "users:manage"))

	tryUserChanges(t, admin, limited, bob.ID, http.StatusForbidden)
	limited.Want(http.StatusForbidden, "POST", "/api/v1/invite", nil, nil)
	if e := lastEvent(t, admin, "user.create"); e.Outcome != "denied" || e.Reason != "permission_removed" {
		t.Errorf("recorded %+v", e)
	}
	tryUserChanges(t, admin, full, bob.ID, 0)
	full.Want(http.StatusNoContent, "POST", "/api/v1/invite", nil, nil)
}

// A caller who loses access while the request is on its way is told why, and so
// is the audit log, also when that is noticed before the write begins.
func TestCallerLostBeforePasswordIsHashed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		query, reason string
		status        int
	}{
		"role removed": {"UPDATE user_roles SET role = 'viewer' WHERE user_id = ?", "permission_removed", http.StatusForbidden},
		"disabled":     {"UPDATE users SET disabled_at = 1 WHERE id = ?", "access_ended", http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var carol user
			s := productServer(t, func(_ context.Context, s *apptest.Server) { execSQL(t, s, tc.query, carol.ID) })
			admin := s.Admin()
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carol", "admin"), &carol)
			s.SignIn("carol", apptest.AdminPassword).Want(tc.status, "POST", "/api/v1/invite", nil, nil)
			if e := lastEvent(t, admin, "user.create"); e.Outcome != "denied" || e.Reason != tc.reason || e.Actor.Name != "carol" {
				t.Errorf("recorded %+v", e)
			}
			if n := column(t, s, "SELECT count(*) FROM users WHERE username = 'guest'"); n[0] != "0" {
				t.Error("the user was added")
			}
		})
	}
}

// Whoever may manage users without being an administrator changes the others,
// but no administrator, and makes nobody one.
func TestManagersLeaveAdministratorsAlone(t *testing.T) {
	t.Parallel()
	s := apptest.NewWith(t, func(o *app.Options) {
		app.AddPermissions(o, identity.Permission{Permission: identity.UsersManage, Label: "Manage users", From: identity.RoleEditor})
	})
	admin := s.Admin()
	var mia, bob, root user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("mia", "editor"), &mia)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("root", "admin"), &root)
	manager := s.SignIn("mia", apptest.AdminPassword)

	for _, u := range []user{root, bob} {
		manager.Put(http.StatusForbidden, "/api/v1/users/"+u.ID, map[string]any{"username": u.Username, "roles": []string{"admin"}, "display_name": "New"}, nil)
	}
	manager.Put(http.StatusForbidden, "/api/v1/users/"+root.ID, map[string]any{"username": "root", "roles": []string{"viewer"}}, nil)
	manager.Put(http.StatusForbidden, "/api/v1/users/"+root.ID, map[string]any{"username": "root", "roles": []string{"admin"}, "password": newPassword}, nil)
	manager.Put(http.StatusForbidden, "/api/v1/users/"+root.ID, map[string]any{"username": "root", "roles": []string{"admin"}, "disabled": true}, nil)
	manager.Want(http.StatusForbidden, "POST", "/api/v1/users/"+root.ID+"/reset-two-factor", nil, nil)
	manager.Want(http.StatusForbidden, "DELETE", "/api/v1/users/"+root.ID, nil, nil)
	manager.Want(http.StatusForbidden, "POST", "/api/v1/users", newUser("max", "admin"), nil)
	for _, roles := range [][]string{{"admin"}, {"viewer"}} {
		manager.Put(http.StatusForbidden, "/api/v1/users/"+mia.ID, map[string]any{"username": "mia", "roles": roles}, nil)
	}

	var now identity.User
	admin.Want(http.StatusOK, "GET", "/api/v1/users/"+root.ID, nil, &now)
	if now.Disabled || now.DisplayName != "" || !slices.Equal(now.Roles, []rbac.Role{identity.RoleAdmin}) {
		t.Errorf("the administrator is now %+v", now)
	}
	s.SignIn("root", apptest.AdminPassword)

	manager.Put(http.StatusOK, "/api/v1/users/"+bob.ID, map[string]any{"username": "bob", "roles": []string{"editor"}}, nil)
	tryUserChanges(t, admin, manager, bob.ID, 0)
}

// The roles that groups give count wherever the server decides what somebody
// may do. The API shows those of the account itself.
func TestRolesOfGroupsCount(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob, carl user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	exec(t, s, "INSERT INTO auth_groups (id, name, description, version, created_at, updated_at) VALUES ('grp_1', 'Owners', '', 1, 1, 1)")
	exec(t, s, "INSERT INTO auth_group_roles (group_id, role) VALUES ('grp_1', 'admin')")
	exec(t, s, "INSERT INTO auth_group_members (group_id, user_id, created_at) VALUES ('grp_1', '"+bob.ID+"', 1)")
	// The next change of an account puts the stored roles in force.
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carl", "viewer"), &carl)

	asBob := s.SignIn("bob", apptest.AdminPassword)
	tryUserChanges(t, admin, asBob, carl.ID, 0)
	if roles, err := s.Users.RolesNow(t.Context(), bob.ID); err != nil || !slices.Equal(roles, []rbac.Role{"admin", "viewer"}) {
		t.Errorf("holds %v, %v", roles, err)
	}
	var shown identity.User
	admin.Want(http.StatusOK, "GET", "/api/v1/users/"+bob.ID, nil, &shown)
	if !slices.Equal(shown.Roles, []rbac.Role{"viewer"}) {
		t.Errorf("the API shows %v", shown.Roles)
	}
}
