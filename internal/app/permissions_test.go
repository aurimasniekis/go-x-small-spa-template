package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

func wait(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(soon):
		t.Fatal(what + " did not happen")
	}
}

// holdAfterCommit makes every recorded change wait after its commit until
// release is called. entered receives when one waits.
func holdAfterCommit(t *testing.T, s *apptest.Server) (entered <-chan struct{}, release func()) {
	t.Helper()
	in, out := make(chan struct{}, 10), make(chan struct{})
	s.Store.OnRecord(func(_ context.Context, tx *sqlitedb.Tx, _ store.Change) error {
		tx.AfterCommit(func() {
			in <- struct{}{}
			<-out
		})
		return nil
	})
	release = sync.OnceFunc(func() { close(out) })
	t.Cleanup(release) // before the server stops, also when the test fails
	return in, release
}

// A caller that hangs up once their change is committed does not leave the old
// roles in force.
func TestRolesLoadOutlivesCaller(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	ctx, cancel := context.WithCancel(store.System(t.Context(), "test"))
	defer cancel()
	s.Store.OnRecord(func(_ context.Context, tx *sqlitedb.Tx, _ store.Change) error {
		tx.AfterCommit(cancel)
		return nil
	})
	if _, err := s.Users.Create(ctx, identity.UserInput{Username: "bob", Roles: []rbac.Role{identity.RoleAdmin}, Password: apptest.AdminPassword}); err != nil {
		t.Fatal(err)
	}
	s.SignIn("bob", apptest.AdminPassword).Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
}

// Streams learn of new roles from the change feed, so whatever changes the
// roles or the state of an account is in it, or did not happen.
func TestAccountChangesAreInTheFeed(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	ctx := store.System(t.Context(), "test")
	var fail error
	s.Store.OnRecord(func(context.Context, *sqlitedb.Tx, store.Change) error { return fail })
	any := func(identity.User) error { return nil }
	input := func(disabled bool, roles ...rbac.Role) identity.UserInput {
		return identity.UserInput{Username: "bob", Roles: roles, Disabled: disabled}
	}
	bob, err := s.Users.Create(ctx, input(false, identity.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	last := latest(t, s)
	for _, step := range []struct {
		name string
		act  func() error
	}{
		{"roles", func() error {
			_, err := s.Users.Update(ctx, bob.ID, input(false, identity.RoleViewer), any)
			return err
		}},
		{"disabling", func() error { _, err := s.Users.Update(ctx, bob.ID, input(true, identity.RoleViewer), any); return err }},
		{"enabling", func() error {
			_, err := s.Users.Update(ctx, bob.ID, input(false, identity.RoleViewer), any)
			return err
		}},
		{"deleting", func() error { return s.Users.Delete(ctx, bob.ID) }},
	} {
		before, err := s.Users.RolesNow(ctx, bob.ID)
		if err != nil {
			t.Fatal(err)
		}
		fail = errors.New("not recorded")
		if err := step.act(); !errors.Is(err, fail) {
			t.Errorf("%s: %v without a record", step.name, err)
		}
		if now, err := s.Users.RolesNow(ctx, bob.ID); err != nil || !slices.Equal(now, before) {
			t.Errorf("%s: the roles went from %v to %v without a record: %v", step.name, before, now, err)
		}
		fail = nil
		if err := step.act(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got := since(t, s, last)
		// The number after the last one, though a change was rolled back between.
		if len(got) != 1 || got[0].Seq != last+1 || got[0].Type != "user" || got[0].ID != bob.ID {
			t.Errorf("%s: the feed has %+v after %d", step.name, got, last)
		}
		last = latest(t, s)
	}
}

// A disabled account hears nothing, and again once it is enabled.
func TestChangeStreamFollowsDisabling(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	events := readEvents(t, s.WithToken(s.SignIn("bob", apptest.AdminPassword).Token("users:manage")))
	next(t, events, "position")
	disable := func(disabled bool) {
		admin.Put(http.StatusOK, "/api/v1/users/"+bob.ID, map[string]any{"username": "bob", "roles": []string{"admin"}, "disabled": disabled}, nil)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carl", "viewer"), nil)
	next(t, events, "change")
	disable(true)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("dora", "viewer"), nil)
	quiet(t, events)
	disable(false)
	next(t, events, "change")
}

// A token whose limits cannot be read opens no stream.
func TestChangeStreamNeedsTokenScope(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	token := s.WithToken(s.Admin().Token("*:*"))
	app.FailTokenScope(s.App, errors.New("broken"))
	ctx, cancel := context.WithTimeout(t.Context(), soon)
	defer cancel()
	res := token.Do(ctx, "GET", "/api/v1/changes?live=1", nil, nil)
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("got %s, want no stream", res.Status)
	}
}

// Revoking the token of a running tool call does not stop the tool, so its
// answer still arrives.
func TestRevokedTokenKeepsToolAnswer(t *testing.T) {
	t.Parallel()
	const create = `"name":"create_user","arguments":{"body":{"username":"bob","roles":["viewer"],"password":"` + apptest.AdminPassword + `"}}`
	for version, request := range map[string]struct {
		params string
		header http.Header
	}{
		"2025-06-18": {params: create},
		"2026-07-28": {
			params: create + `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`,
			header: http.Header{"Mcp-Method": {"tools/call"}, "Mcp-Name": {"create_user"}},
		},
	} {
		t.Run(version, func(t *testing.T) {
			const recheck = 50 * time.Millisecond
			s := apptest.NewWith(t, func(o *app.Options) { o.StreamRecheck = recheck })
			admin := s.Admin()
			issued := issue(t, admin, "*", "*")
			header := request.header.Clone()
			if header == nil {
				header = http.Header{}
			}
			header.Set("Content-Type", "application/json")
			header.Set("Accept", "application/json, text/event-stream")
			header.Set("Mcp-Protocol-Version", version)
			entered, release := holdAfterCommit(t, s) // the user is stored, the tool runs on
			answer := make(chan string, 1)
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				res := s.WithToken(issued.Token).Send(ctx, "POST", "/mcp",
					strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+request.params+`}}`), header)
				defer func() { _ = res.Body.Close() }()
				b, err := io.ReadAll(res.Body)
				if err != nil {
					t.Error(err)
				}
				answer <- res.Status + " " + string(b)
			}()
			wait(t, entered, "the tool call")
			admin.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+issued.ID, nil, nil)
			select {
			case got := <-answer:
				t.Fatalf("answered before the tool was done: %s", got)
			case <-time.After(6 * recheck): // the revocation is noticed
			}
			release()
			select {
			case got := <-answer:
				if !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"result"`) || !strings.Contains(got, "bob") || strings.Contains(got, `"isError":true`) {
					t.Errorf("answered %s", got)
				}
			case <-time.After(soon):
				t.Error("no answer")
			}
		})
	}
}
