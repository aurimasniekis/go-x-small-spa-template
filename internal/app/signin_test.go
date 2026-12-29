package app_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/conformance"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/linktest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

type issuedToken struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

func issue(t *testing.T, c *apptest.Client, object, action string) (out issuedToken) {
	t.Helper()
	c.Want(http.StatusCreated, "POST", "/api/v1/auth/tokens",
		map[string]any{"name": "test", "permissions": []map[string]string{{"object": object, "action": action}}}, &out)
	return out
}

func lastEvent(t *testing.T, c *apptest.Client, action string) auditEvent {
	t.Helper()
	var log list[auditEvent]
	c.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=1&action="+action, nil, &log)
	if len(log.Items) == 0 {
		t.Fatalf("no %s event", action)
	}
	return log.Items[0]
}

// Every way in records who acted and how, with the request's ID and channel. A
// tool call of the MCP server is the request to /mcp, not one of its own.
func TestAuditKeepsRequestMetadata(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	full := issue(t, admin, "*", "*")
	// request is the ID the answer named, or "" where the test does not see it.
	check := func(how, action, channel, via, run, request string) {
		t.Helper()
		e := lastEvent(t, admin, action)
		if e.Meta.RequestID == "" || request != "" && e.Meta.RequestID != request || e.Meta.Via != channel || e.Meta.IP != "127.0.0.1" || e.Meta.UserAgent == "" {
			t.Errorf("%s: request %+v", how, e.Meta)
		}
		if e.Actor.Name != apptest.AdminName || e.Actor.Via != via || e.Actor.Run == "" || run != "" && e.Actor.Run != run {
			t.Errorf("%s: actor %+v", how, e.Actor)
		}
	}

	var made user
	h := admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &made)
	check("browser", "user.create", "http", "session", "", h.Get("X-Request-ID"))

	h = s.WithToken(full.Token).Want(http.StatusCreated, "POST", "/api/v1/users", newUser("carol", "viewer"), nil)
	check("API token", "user.create", "http", "token", full.ID, h.Get("X-Request-ID"))

	h = s.WithToken(full.Token).Want(http.StatusOK, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "create_user", "arguments": map[string]any{"body": newUser("dan", "viewer")}}},
		nil, http.Header{"Accept": {"application/json, text/event-stream"}})
	check("MCP", "user.create", "mcp", "token", full.ID, h.Get("X-Request-ID"))

	linktest.Conformance(t, s.Handler(), "", s.Link(), conformance.Fixtures{Resources: map[string]conformance.ResourceFixture{
		"settings": {
			Create: map[string]any{"section": "general", "values": `{"instance_name":"Terraform"}`},
			Update: map[string]any{"section": "general", "values": `{"instance_name":"Terraform", "timezone":"Europe/Vilnius"}`},
		},
	}}, map[string]string{"Authorization": "Bearer " + full.Token, "User-Agent": "terraform"})
	check("TerraLink", "settings.update", "http", "token", full.ID, "")
}

// Which credential counts where pages and API clients share a route.
func TestSignInPaths(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), nil)
	viewer := s.SignIn("vera", apptest.AdminPassword)
	narrow := issue(t, admin, "audit", "read").Token // of the administrator

	bearer := http.Header{"Authorization": {"Bearer " + narrow}}
	bad := http.Header{"Authorization": {"Bearer nonsense"}}
	empty := http.Header{"Authorization": {"Bearer"}}
	basic := http.Header{"Authorization": {"Basic dXNlcjpwYXNz"}}

	// A Bearer token counts alone: the session beside it, which may more or
	// less, is not read.
	admin.Want(http.StatusForbidden, "GET", "/api/v1/users", nil, nil, bearer)
	admin.Want(http.StatusForbidden, "GET", "/metrics", nil, nil, bearer)
	viewer.Want(http.StatusOK, "GET", "/api/v1/audit-events", nil, nil, bearer)
	for _, h := range []http.Header{bad, empty} {
		for _, path := range []string{"/api/v1/users", "/api/v1/changes", "/metrics", "/api/v1/setup"} {
			got := admin.Want(http.StatusUnauthorized, "GET", path, nil, nil, h)
			if got.Get("WWW-Authenticate") == "" {
				t.Errorf("%s with %q: no challenge", path, h.Get("Authorization"))
			}
		}
	}
	// A token needs no CSRF token; a session does, whatever else is sent.
	admin.WithoutCSRF().Want(http.StatusForbidden, "POST", "/api/v1/users", newUser("eve", "admin"), nil, basic)
	// Another scheme, such as a proxy's own password, leaves the session.
	admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, nil, basic)
	admin.Want(http.StatusOK, "GET", "/metrics", nil, nil, basic)
	s.Anonymous().Want(http.StatusUnauthorized, "GET", "/api/v1/users", nil, nil, basic)
	// The MCP server takes tokens only, also beside a session.
	ping := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	admin.Want(http.StatusUnauthorized, "POST", "/mcp", ping, nil, basic)
	admin.Want(http.StatusUnauthorized, "POST", "/mcp", ping, nil, bad)

	// A tool without a permission is for every token.
	if some := tools(t, connect(t, s, narrow)); !slices.Contains(some, "get_version") {
		t.Errorf("a token for the audit log sees %v", some)
	}
}

// closed fails the test unless the stream ends soon.
func closed(t *testing.T, events <-chan string) {
	t.Helper()
	deadline := time.After(soon)
	for {
		select {
		case _, open := <-events:
			if !open {
				return
			}
		case <-deadline:
			t.Error("the stream stayed open")
			return
		}
	}
}

func next(t *testing.T, events <-chan string, want string) {
	t.Helper()
	select {
	case e, open := <-events:
		if !open || e != want {
			t.Fatalf("got %q (open: %v), want %s", e, open, want)
		}
	case <-time.After(soon):
		t.Fatalf("no %s event", want)
	}
}

func TestStreamEndsWithSignOut(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	events := readEvents(t, admin)
	next(t, events, "position")
	admin.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
	closed(t, events)
}

func TestRevokedTokenEndsStream(t *testing.T) {
	t.Parallel()
	const recheck = 50 * time.Millisecond
	s := apptest.NewWith(t, func(o *app.Options) { o.StreamRecheck = recheck })
	admin := s.Admin()
	issued := issue(t, admin, "users", "manage")
	events := readEvents(t, s.WithToken(issued.Token))
	next(t, events, "position")
	time.Sleep(4 * recheck) // a good token stays through its checks
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	next(t, events, "change")
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+issued.ID, nil, nil)
	closed(t, events)
}

// listen subscribes to the MCP server and returns the rest of the answer, once
// the server has said that it listens.
func listen(t *testing.T, s *apptest.Server, token string) *bufio.Reader {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	const version = "2026-07-28" // of the protocol, one that has subscriptions/listen
	res := s.WithToken(token).Send(ctx, "POST", "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},`+
			`"_meta":{"io.modelcontextprotocol/protocolVersion":"`+version+`","io.modelcontextprotocol/clientCapabilities":{}}}}`),
		http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"},
			"Mcp-Protocol-Version": {version}, "Mcp-Method": {"subscriptions/listen"}})
	t.Cleanup(func() { _ = res.Body.Close() })
	stream := bufio.NewReader(res.Body)
	for {
		line, err := stream.ReadString('\n')
		if err != nil {
			t.Fatalf("%s: not subscribed: %q: %v", res.Status, line, err)
		}
		if strings.Contains(line, "notifications/subscriptions/acknowledged") {
			return stream
		}
	}
}

// A client that subscribed to the MCP server does not hold up shutdown.
func TestShutdownEndsListen(t *testing.T) {
	t.Parallel()
	s, stop := apptest.Serve(t)
	stream := listen(t, s, s.Admin().Token("*:*"))
	stopped(t, stopping(stop))
	if rest, err := io.ReadAll(stream); err != nil || !strings.Contains(string(rest), `"result"`) {
		t.Errorf("the subscription ended with %q, %v", rest, err)
	}
}

func TestRevokedTokenEndsListen(t *testing.T) {
	t.Parallel()
	const recheck = 50 * time.Millisecond
	s := apptest.NewWith(t, func(o *app.Options) { o.StreamRecheck = recheck })
	admin := s.Admin()
	issued := issue(t, admin, "*", "*")
	stream := listen(t, s, issued.Token)
	ended := make(chan struct{})
	var rest []byte
	go func() {
		defer close(ended)
		rest, _ = io.ReadAll(stream)
	}()
	select { // a good token stays through its checks
	case <-ended:
		t.Fatal("the subscription ended by itself")
	case <-time.After(4 * recheck):
	}
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+issued.ID, nil, nil)
	select {
	case <-ended:
		if !strings.Contains(string(rest), `"result"`) {
			t.Errorf("the subscription ended with %q", rest)
		}
	case <-time.After(soon):
		t.Error("the subscription stayed open")
	}
}
