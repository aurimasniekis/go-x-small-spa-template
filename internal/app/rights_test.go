package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// holdRolesLoad makes every load of the roles wait until release is called.
// entered receives when one waits.
func holdRolesLoad(t *testing.T, s *apptest.Server) (entered <-chan struct{}, release func()) {
	t.Helper()
	in, out := make(chan struct{}, 10), make(chan struct{})
	app.BeforeRolesLoad(s.App, func(context.Context) error {
		in <- struct{}{}
		<-out
		return nil
	})
	release = sync.OnceFunc(func() { close(out) })
	t.Cleanup(release) // before the server stops, also when the test fails
	return in, release
}

func wait(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(soon):
		t.Fatal(what + " did not happen")
	}
}

// From the commit of a change to the accounts until the new roles are loaded,
// an open stream says nothing, and then it hears of the change.
func TestChangeStreamWaitsForNewRoles(t *testing.T) {
	for name, change := range map[string]func(admin *apptest.Client, path string){
		"create": func(admin *apptest.Client, _ string) {
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carl", "viewer"), nil)
		},
		"update": func(admin *apptest.Client, path string) {
			admin.Put(http.StatusOK, path, map[string]any{"username": "bob", "roles": []string{"editor"}}, nil)
		},
		"delete": func(admin *apptest.Client, path string) {
			admin.Want(http.StatusNoContent, "DELETE", path, nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			var bob user
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
			events := readEvents(t, admin)
			next(t, events, "position")
			entered, release := holdRolesLoad(t, s)
			done := make(chan struct{})
			go func() {
				defer close(done)
				change(admin, "/api/v1/users/"+bob.ID)
			}()
			wait(t, entered, "loading the roles")
			quiet(t, events)
			release()
			next(t, events, "change")
			wait(t, done, "the answer")
		})
	}
}

// When the roles cannot be loaded, no stream hears anything until they can,
// and the server tries again by itself. Nothing is lost.
func TestChangeStreamWaitsAfterFailedRolesLoad(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	admins := readEvents(t, admin)
	bobs := readEvents(t, s.WithToken(s.SignIn("bob", apptest.AdminPassword).Token("users:manage")))
	leaver := s.Admin()
	left := readEvents(t, leaver)
	for _, events := range []<-chan string{admins, bobs, left} {
		next(t, events, "position")
	}
	var broken atomic.Bool
	app.BeforeRolesLoad(s.App, func(context.Context) error {
		if broken.Load() {
			return errors.New("broken")
		}
		return nil
	})

	broken.Store(true)
	admin.Put(http.StatusInternalServerError, "/api/v1/users/"+bob.ID, map[string]any{"username": "bob", "roles": []string{"viewer"}}, nil)
	admin.Put(http.StatusOK, "/api/v1/settings/general", map[string]any{"instance_name": "Renamed", "timezone": ""}, nil)
	late := readEvents(t, admin)
	next(t, late, "position")
	for _, events := range []<-chan string{admins, bobs, left, late} {
		quiet(t, events)
	}
	// A waiting stream still ends with its session.
	leaver.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
	closed(t, left)

	broken.Store(false) // nobody does anything else
	next(t, admins, "change")
	next(t, admins, "change")
	quiet(t, bobs)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carl", "viewer"), nil)
	next(t, admins, "change")
	quiet(t, bobs)
}

// A stream that waits for the roles does not hold up shutdown.
func TestShutdownEndsWaitingStream(t *testing.T) {
	s, stop := apptest.Serve(t)
	admin := s.Admin()
	events := readEvents(t, admin)
	next(t, events, "position")
	app.BeforeRolesLoad(s.App, func(context.Context) error { return errors.New("broken") })
	admin.Want(http.StatusInternalServerError, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	quiet(t, events)
	stopped(t, stopping(stop))
}

// A caller that hangs up once their change is committed does not leave the
// roles unloaded.
func TestRolesLoadOutlivesCaller(t *testing.T) {
	s := apptest.New(t)
	ctx, cancel := context.WithCancel(store.System(t.Context(), "test"))
	defer cancel()
	loaded := errors.New("the roles were not loaded")
	app.BeforeRolesLoad(s.App, func(load context.Context) error {
		cancel()
		loaded = load.Err()
		return loaded
	})
	_, err := s.App.Users.Create(ctx, identity.UserInput{Username: "bob", Password: apptest.AdminPassword})
	if err != nil || loaded != nil {
		t.Errorf("create: %v, load: %v", err, loaded)
	}
}

// A disabled account hears nothing, and again once it is enabled.
func TestChangeStreamFollowsDisabling(t *testing.T) {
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
			entered, release := holdRolesLoad(t, s) // the user is stored, the tool runs on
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
