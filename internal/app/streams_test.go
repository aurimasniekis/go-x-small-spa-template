package app_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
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
	for e := range hidden { // a viewer may not see users, only the end
		if e != "end" {
			t.Errorf("the viewer received %q", e)
		}
	}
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
