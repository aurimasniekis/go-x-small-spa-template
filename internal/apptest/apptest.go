// Package apptest runs the whole server for tests and talks to it like a
// browser or an API client.
package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/buildinfo"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// Admin credentials of every test server.
const (
	AdminName     = "admin"
	AdminPassword = "correct horse battery staple"
)

// answerWithin is far more than any answer takes.
const answerWithin = 30 * time.Second

// Server is a running server.
type Server struct {
	*app.App
	URL string
	tb  testing.TB

	cfg     config.Config
	options func(*app.Options)
	handler atomic.Pointer[http.Handler]
	logs    buffer
}

// PasswordParams make password hashing cost next to nothing. A test signs in
// again and again, and the race detector makes each real hash slow.
func PasswordParams() *password.Params {
	return &password.Params{Memory: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}
}

// emptyDatabase is the database of a server that has started once on nothing:
// migrated, with no account and no key. Migrating is most of a start under the
// race detector, so New begins each server with a copy of it.
var emptyDatabase = sync.OnceValues(func() (_ []byte, err error) {
	dir, err := os.MkdirTemp("", "apptest-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	ctx := context.Background()
	cfg := config.Config{
		Data: config.Data{Dir: dir}, Features: config.AllFeatures(),
		HTTP: config.HTTP{ExternalURL: "http://127.0.0.1"},
	}
	a, err := app.New(ctx, cfg, app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: PasswordParams()})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, a.Close()) }()
	// Each server makes its own keys, under its own master key.
	for _, q := range []string{"DELETE FROM keyring_keys", "DELETE FROM keyring_canary"} {
		if _, err := a.Store.Write().ExecContext(ctx, q); err != nil {
			return nil, err
		}
	}
	copied := filepath.Join(dir, "copy.db")
	if err := a.Store.Snapshot(ctx, copied); err != nil {
		return nil, err
	}
	return os.ReadFile(copied)
})

// seed puts the empty database where cfg has it, unless one is there already.
func seed(cfg config.Config) error {
	path := cfg.DatabasePath()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b, err := emptyDatabase()
	if err != nil {
		return fmt.Errorf("prepare the empty database: %w", err)
	}
	return os.WriteFile(path, b, 0o600)
}

// New starts a server with every module on and no data, but for the migrated
// database, and without background work: see Server.Work. It stops with the
// test.
// configure functions change the configuration before the server starts.
func New(tb testing.TB, configure ...func(*config.Config)) *Server {
	tb.Helper()
	return NewWith(tb, nil, configure...)
}

// NewWith is New with options for the app, such as the network policy of a
// local identity provider.
func NewWith(tb testing.TB, options func(*app.Options), configure ...func(*config.Config)) *Server {
	tb.Helper()
	s := &Server{tb: tb, options: options, cfg: config.Config{
		Data:      config.Data{Dir: tb.TempDir()},
		Bootstrap: config.Bootstrap{Username: AdminName, Password: gxconfig.NewSecret(AdminPassword)},
		Features:  config.AllFeatures(),
	}}
	for _, c := range configure {
		c(&s.cfg)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := s.handler.Load(); h != nil {
			(*h).ServeHTTP(w, r)
			return
		}
		http.Error(w, "the server is restarting", http.StatusServiceUnavailable)
	}))
	s.cfg.HTTP.ExternalURL = "http://" + srv.Listener.Addr().String()
	if err := seed(s.cfg); err != nil {
		srv.Close()
		tb.Fatal(err)
	}
	if err := s.open(); err != nil {
		srv.Close()
		tb.Fatal(err)
	}
	srv.Start()
	s.URL = srv.URL
	tb.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		if err := s.Close(); err != nil {
			tb.Error(err)
		}
	})
	return s
}

func (s *Server) open() error {
	o := app.Options{Info: buildinfo.Info{Version: "test", Commit: "0123abc"}, Log: slog.New(slog.DiscardHandler), PasswordParams: PasswordParams()}
	if s.options != nil {
		s.options(&o)
	}
	a, err := app.New(s.tb.Context(), s.cfg, o)
	if err != nil {
		return err
	}
	s.App = a
	h := a.Handler()
	s.handler.Store(&h)
	return nil
}

// Restart stops the server and starts it again on the same data, at the same
// address, as an upgrade or a crash and restart would. Callers answered
// meanwhile get 503.
func (s *Server) Restart() {
	s.tb.Helper()
	s.handler.Store(nil)
	if err := s.Close(); err != nil {
		s.tb.Fatal(err)
	}
	if err := s.open(); err != nil {
		s.tb.Fatal(err)
	}
}

// Serve starts a server on an empty data directory the way the serve command does,
// listening by itself, so that a test can shut it down. stop begins the
// shutdown and returns how [app.App.Run] ended; the test stops the server
// anyway when it ends.
func Serve(tb testing.TB, configure ...func(*config.Config)) (s *Server, stop func() error) {
	tb.Helper()
	l, err := (&net.ListenConfig{}).Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	// Run closes the listener; this is for a test that fails before.
	tb.Cleanup(func() { _ = l.Close() })
	addr := l.Addr().String()
	s = &Server{tb: tb, URL: "http://" + addr, cfg: config.Config{
		Data:      config.Data{Dir: tb.TempDir()},
		Bootstrap: config.Bootstrap{Username: AdminName, Password: gxconfig.NewSecret(AdminPassword)},
		HTTP:      config.HTTP{Listen: addr, ExternalURL: "http://" + addr},
		Features:  config.AllFeatures(),
	}}
	s.options = func(o *app.Options) {
		o.Listener, o.Log = l, slog.New(slog.NewJSONHandler(&s.logs, nil))
	}
	for _, c := range configure {
		c(&s.cfg)
	}
	if err := s.open(); err != nil {
		tb.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A Run that fails early leaves the listener open, and the wait for
		// the server below hanging.
		defer func() { _ = l.Close() }()
		runErr = s.Run(ctx)
	}()
	stop = func() error {
		cancel()
		<-done
		return runErr
	}
	tb.Cleanup(func() {
		_ = stop()
		if err := s.Close(); err != nil {
			tb.Error(err)
		}
	})
	for {
		req, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, s.URL+"/healthz", nil)
		if err != nil {
			tb.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = res.Body.Close()
			return s, stop
		}
		select {
		case <-done:
			tb.Fatalf("the server stopped: %v", runErr)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Logs returns what a server started with Serve has logged, as JSON lines.
func (s *Server) Logs() string { return s.logs.String() }

// buffer is a bytes.Buffer for several goroutines.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Client is a caller with its own cookies.
type Client struct {
	srv   *Server
	http  *http.Client
	csrf  string
	token string
}

// Work starts the background work, which stops with the test.
func (s *Server) Work() {
	stop := s.StartJobs(context.Background())
	s.tb.Cleanup(stop)
}

// Token issues an API token of c's user with the permissions, such as
// users:manage.
func (c *Client) Token(perms ...string) string {
	c.srv.tb.Helper()
	list := []map[string]string{}
	for _, p := range perms {
		object, action, _ := strings.Cut(p, ":")
		list = append(list, map[string]string{"object": object, "action": action})
	}
	var issued struct {
		Token string `json:"token"`
	}
	c.Want(http.StatusCreated, "POST", "/api/v1/auth/tokens", map[string]any{"name": "test", "permissions": list}, &issued)
	return issued.Token
}

// Put replaces a versioned resource: it reads the current entity tag first.
func (c *Client) Put(status int, path string, body, out any) {
	c.srv.tb.Helper()
	etag := c.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	c.Want(status, "PUT", path, body, out, http.Header{"If-Match": {etag}})
}

// Eventually waits until ok holds.
func Eventually(tb testing.TB, what string, ok func() bool) {
	tb.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			tb.Fatalf("%s did not happen", what)
		}
	}
}

// Reconfigure changes the configuration and restarts the server with it, as
// an operator editing the configuration file would.
func (s *Server) Reconfigure(configure ...func(*config.Config)) {
	s.tb.Helper()
	for _, c := range configure {
		c(&s.cfg)
	}
	s.Restart()
}

// Anonymous returns a caller that is not signed in.
func (s *Server) Anonymous() *Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.tb.Fatal(err)
	}
	return &Client{srv: s, http: &http.Client{Jar: jar}}
}

// WithToken returns a caller that sends an API token.
func (s *Server) WithToken(raw string) *Client {
	return &Client{srv: s, http: &http.Client{}, token: raw}
}

// SignIn returns a signed-in browser.
func (s *Server) SignIn(username, pw string) *Client {
	s.tb.Helper()
	c := s.Anonymous()
	var me struct {
		Authenticated bool   `json:"authenticated"`
		CSRF          string `json:"csrf_token"`
	}
	c.Want(http.StatusOK, "POST", "/api/v1/auth/login", map[string]string{"username": username, "password": pw}, &me)
	if !me.Authenticated || me.CSRF == "" {
		s.tb.Fatalf("sign-in as %s gave %+v", username, me)
	}
	c.csrf = me.CSRF
	return c
}

// Admin returns the signed-in administrator.
func (s *Server) Admin() *Client { s.tb.Helper(); return s.SignIn(AdminName, AdminPassword) }

// Renewed takes the CSRF token of the session c has now. The server replaces
// the session, and with it the token, when a second factor or a password is set.
func (c *Client) Renewed() {
	c.srv.tb.Helper()
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me)
	c.csrf = me.CSRF
}

// NoRedirects returns the same browser, with the same cookies, that answers
// redirects instead of following them, as single sign-on needs.
func (c *Client) NoRedirects() *Client {
	cp := *c
	h := *c.http
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cp.http = &h
	return &cp
}

// WithoutCSRF returns the same browser without the CSRF token.
func (c *Client) WithoutCSRF() *Client { cp := *c; cp.csrf = ""; return &cp }

// Do sends a request; the caller closes the body.
func (c *Client) Do(ctx context.Context, method, path string, body any, header http.Header) *http.Response {
	c.srv.tb.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.srv.tb.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.srv.URL+path, r)
	if err != nil {
		c.srv.tb.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		req.Header.Set("Origin", c.srv.URL)
		if c.csrf != "" {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.srv.tb.Fatal(err)
	}
	return res
}

// Send sends a request with a body as it is; the caller closes the answer's.
func (c *Client) Send(ctx context.Context, method, path string, r io.Reader, header http.Header) *http.Response {
	c.srv.tb.Helper()
	req, err := http.NewRequestWithContext(ctx, method, c.srv.URL+path, r)
	if err != nil {
		c.srv.tb.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		req.Header.Set("Origin", c.srv.URL)
		if c.csrf != "" {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.srv.tb.Fatal(err)
	}
	return res
}

// Want sends a request, requires the status, decodes the answer into out
// unless it is nil and returns the headers. An answer that does not end, such
// as a stream that should have been refused, fails the test.
func (c *Client) Want(status int, method, path string, body, out any, header ...http.Header) http.Header {
	c.srv.tb.Helper()
	var h http.Header
	if len(header) > 0 {
		h = header[0]
	}
	ctx, cancel := context.WithTimeout(c.srv.tb.Context(), answerWithin)
	defer cancel()
	res := c.Do(ctx, method, path, body, h)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if res.StatusCode != status {
		c.srv.tb.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, status, b)
	}
	if err != nil {
		c.srv.tb.Fatalf("%s %s: read the answer: %v", method, path, err)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.srv.tb.Fatalf("%s %s: %v in %s", method, path, err, b)
		}
	}
	return res.Header
}

// CheckIfMatch checks how an update answers the If-Match values that a form
// can send, also after a compressing proxy has changed the tag of an answer.
// path is one resource and save(n) is the body of its nth save; every save
// must change the resource, so an earlier tag is an old version.
func CheckIfMatch(t *testing.T, c *Client, path string, save func(n int) any) {
	t.Helper()
	n := 0
	current := func() string {
		t.Helper()
		return c.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	}
	send := func(header string, body any) int {
		t.Helper()
		var h http.Header
		if header != "" {
			h = http.Header{"If-Match": {header}}
		}
		res := c.Do(t.Context(), "PUT", path, body, h)
		_ = res.Body.Close()
		return res.StatusCode
	}
	next := func() any { n++; return save(n) }
	// withCoding puts a content coding inside the quotes, as a proxy does.
	withCoding := func(tag, coding string) string {
		return strings.TrimSuffix(tag, "\"") + "-" + coding + "\""
	}
	accepted := []struct {
		name string
		tag  func(cur string) string
	}{
		{"same tag", func(cur string) string { return cur }},
		{"weak", func(cur string) string { return "W/" + cur }},
		{"gzip", func(cur string) string { return withCoding(cur, "gzip") }},
		{"br", func(cur string) string { return withCoding(cur, "br") }},
		{"zstd", func(cur string) string { return withCoding(cur, "zstd") }},
		{"deflate", func(cur string) string { return withCoding(cur, "deflate") }},
		{"weak gzip", func(cur string) string { return "W/" + withCoding(cur, "gzip") }},
		{"any", func(string) string { return "*" }},
	}
	for _, v := range accepted {
		h := v.tag(current())
		if got := send(h, next()); got != http.StatusOK {
			t.Errorf("If-Match %s (%s): got %d, want 200", v.name, h, got)
		}
	}

	old := current()
	if got := send(old, next()); got != http.StatusOK {
		t.Fatalf("the save that makes %s old: got %d, want 200", old, got)
	}
	for _, h := range []string{old, "W/" + old, withCoding(old, "gzip"), withCoding(old, "br"), withCoding(old, "zstd"), withCoding(old, "deflate"), "W/" + withCoding(old, "gzip")} {
		if got := send(h, next()); got != http.StatusPreconditionFailed {
			t.Errorf("an old version If-Match %s: got %d, want 412", h, got)
		}
	}

	for _, h := range []string{"nonsense", "\"nonsense\"", "\"nonsense-gzip\"", "W/\"00000000000000000000000000000000-gzip\"", "W/\"nonsense\""} {
		if got := send(h, next()); got != http.StatusPreconditionFailed {
			t.Errorf("If-Match %s: got %d, want 412", h, got)
		}
	}
	if got := send("", next()); got != http.StatusPreconditionRequired {
		t.Errorf("no If-Match: got %d, want 428", got)
	}
}
