package app_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// readEvents sends the event names of a stream until it closes.
func readEvents(t *testing.T, c *apptest.Client) <-chan string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	res := c.Do(ctx, "GET", "/api/v1/changes?live=1", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("change stream: %s", res.Status)
	}
	out := make(chan string, 100)
	go func() {
		defer close(out)
		defer func() { _ = res.Body.Close() }()
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				out <- name
			}
		}
	}()
	return out
}

func TestChangeStream(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), nil)
	viewer := s.SignIn("vera", apptest.AdminPassword)
	seen, hidden := readEvents(t, admin), readEvents(t, viewer)
	for name, ch := range map[string]<-chan string{"admin": seen, "viewer": hidden} {
		if e := <-ch; e != "position" {
			t.Fatalf("%s: first event is %q", name, e)
		}
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	if e := <-seen; e != "change" {
		t.Fatalf("got %q, want the change", e)
	}
	viewer.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
	select { // a viewer may not see users: the end is all that comes
	case e, open := <-hidden:
		if open {
			t.Errorf("the viewer received %q", e)
		}
	case <-time.After(soon):
		t.Error("the viewer's stream stayed open")
	}
}

// quiet fails the test if the stream says anything, or ends, for a moment.
func quiet(t *testing.T, events <-chan string) {
	t.Helper()
	select {
	case e, open := <-events:
		t.Fatalf("got %q (open: %v), want nothing", e, open)
	case <-time.After(300 * time.Millisecond):
	}
}

// An open stream tells what its caller may see now, not what they might when
// they opened it: with a session and with a token.
func TestChangeStreamFollowsPermissions(t *testing.T) {
	t.Parallel()
	type env struct {
		admin  *apptest.Client
		path   string // of bob
		define func(rbac.Role, []rbac.Permission)
	}
	// setRoles changes what bob is, and returns how many changes a stream
	// that may see users hears of it.
	setRoles := func(e env, roles ...string) int {
		e.admin.Put(http.StatusOK, e.path, map[string]any{"username": "bob", "roles": append([]string{}, roles...)}, nil)
		if len(roles) > 0 && roles[0] == "admin" {
			return 1
		}
		return 0
	}
	// Each takes from an administrator the right to hear about users, and
	// returns how to give it back.
	for name, lose := range map[string]func(t *testing.T, e env) (restore func() int){
		"role removed": func(_ *testing.T, e env) func() int {
			setRoles(e)
			return func() int { return setRoles(e, "admin") }
		},
		"role changed": func(_ *testing.T, e env) func() int {
			setRoles(e, "viewer")
			return func() int { return setRoles(e, "admin") }
		},
		"permission of the role removed": func(_ *testing.T, e env) func() int {
			e.define(identity.RoleAdmin, []rbac.Permission{identity.SettingsRead})
			return func() int { e.define(identity.RoleAdmin, nil); return 0 }
		},
	} {
		for _, openedWithout := range []bool{false, true} {
			title := name
			if openedWithout {
				title += ", stream opened without it" // so it is added while open
			}
			t.Run(title, func(t *testing.T) {
				s := apptest.New(t)
				e := env{admin: s.Admin(), define: app.RedefineRoles(s.App)}
				var bob user
				e.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
				e.path = "/api/v1/users/" + bob.ID
				browser := s.SignIn("bob", apptest.AdminPassword)
				token := s.WithToken(browser.Token("users:manage"))
				n := 0
				create := func() {
					n++
					e.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(fmt.Sprint("user", n), "viewer"), nil)
				}

				var restore func() int
				if openedWithout {
					restore = lose(t, e)
				}
				streams := []<-chan string{readEvents(t, browser), readEvents(t, token)}
				hear := func(count int) {
					t.Helper()
					for _, events := range streams {
						for range count {
							next(t, events, "change")
						}
					}
				}
				silent := func() {
					t.Helper()
					for _, events := range streams {
						quiet(t, events)
					}
				}
				for _, events := range streams {
					next(t, events, "position")
				}
				if !openedWithout {
					create()
					hear(1)
					restore = lose(t, e)
				}
				create()
				silent()

				hear(restore())
				create()
				hear(1)
				silent()
			})
		}
	}
}

// A token hears only what its scope covers, whatever its owner may.
func TestChangeStreamKeepsTokenScope(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	session, token := readEvents(t, admin), readEvents(t, s.WithToken(admin.Token("users:manage")))
	next(t, session, "position")
	next(t, token, "position")
	admin.Put(http.StatusOK, "/api/v1/settings/general", map[string]any{"instance_name": "Renamed", "timezone": ""}, nil)
	next(t, session, "change")
	quiet(t, token)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	next(t, session, "change")
	next(t, token, "change")
}

// soon is far below the server's shutdown deadline of 15 s: a shutdown that
// takes longer waits for something that does not end by itself.
const soon = 5 * time.Second

func stopped(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("shutdown: %v", err)
		}
	case <-time.After(soon):
		t.Errorf("the server was still shutting down after %s", soon)
		<-done
	}
}

func stopping(stop func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- stop() }()
	return done
}

// Shutdown ends event streams and connections that have sent nothing, which
// would otherwise hold it up.
func TestShutdownEndsStreams(t *testing.T) {
	t.Parallel()
	s, stop := apptest.Serve(t)
	apptest.Eventually(t, "getting ready", func() bool {
		res := s.Anonymous().Do(t.Context(), "GET", "/readyz", nil, nil)
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	events := readEvents(t, s.Admin())
	if e := <-events; e != "position" {
		t.Fatalf("first event is %q", e)
	}
	silent, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	s.Anonymous().Want(http.StatusOK, "GET", "/healthz", nil, nil)

	stopped(t, stopping(stop))
	for {
		select {
		case _, open := <-events:
			if !open {
				return
			}
		case <-time.After(soon):
			t.Fatal("the stream did not end")
		}
	}
}

// A request that is being served when shutdown begins still finishes.
func TestShutdownFinishesRequests(t *testing.T) {
	t.Parallel()
	s, stop := apptest.Serve(t)
	admin := s.Admin()
	body, write := io.Pipe()
	arrived := make(chan struct{})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{Got100Continue: func() { close(arrived) }})
	answered := make(chan int, 1)
	go func() {
		res := admin.Send(ctx, "POST", "/api/v1/users", body, http.Header{"Expect": {"100-continue"}, "Content-Type": {"application/json"}})
		_ = res.Body.Close()
		answered <- res.StatusCode
	}()
	select { // the server asks for the body once the handler reads it
	case <-arrived:
	case <-time.After(soon):
		t.Fatal("the request did not arrive")
	}
	done := stopping(stop)
	for { // shutdown has begun once new connections are refused
		c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL, "http://"))
		if err != nil {
			break
		}
		_ = c.Close()
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := io.WriteString(write, `{"username":"late","roles":["viewer"],"password":"`+apptest.AdminPassword+`"}`); err != nil {
		t.Fatal(err)
	}
	_ = write.Close()
	select {
	case code := <-answered:
		if code != http.StatusCreated {
			t.Errorf("the request answered %d", code)
		}
	case <-time.After(soon):
		t.Error("the request did not finish")
	}
	stopped(t, done)
}
