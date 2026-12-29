package app_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

// bearer adds an API token to every request of an MCP client.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, s *apptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: s.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func tools(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (answer string, isErr bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error(), true
	}
	b, _ := json.Marshal(res)
	return string(b), res.IsError
}

// The MCP server is the API: the token decides which tools exist and what
// they may do, and writes are audited as the token's owner.
func TestMCP(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	full := connect(t, s, admin.Token("*:*"))
	all := tools(t, full)
	for _, want := range []string{"list_users", "create_user", "list_audit_events", "get_version", "cleanup_storage"} {
		if !slices.Contains(all, want) {
			t.Errorf("no tool %s in %v", want, all)
		}
	}
	for _, name := range all {
		// The sign-in API is described in the document, but none of it is a tool.
		if strings.HasPrefix(name, "auth") || strings.Contains(name, "setup") || strings.Contains(name, "token") || strings.Contains(name, "password") || strings.Contains(name, "login") {
			t.Errorf("%s is a tool", name)
		}
	}
	if out, isErr := call(t, full, "create_user", map[string]any{"body": newUser("bob", "viewer")}); isErr {
		t.Fatalf("create_user: %s", out)
	}
	if out, isErr := call(t, full, "create_user", map[string]any{"body": newUser("bob", "viewer")}); !isErr || !strings.Contains(out, "already_exists") {
		t.Errorf("a duplicate user: %s", out)
	}
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=user.create&limit=1", nil, &log)
	if e := log.Items[0]; e.Actor.Name != apptest.AdminName || e.Actor.Via != "token" || e.Actor.Run == "" || e.Meta.Via != "mcp" {
		t.Errorf("the tool's write in the audit log: %+v", e)
	}
	var calls list[httpapi.MCPCall]
	admin.Want(http.StatusOK, "GET", "/api/v1/mcp-activity?tool=create_user", nil, &calls)
	if len(calls.Items) != 2 || calls.Items[0].Outcome == calls.Items[1].Outcome || calls.Items[0].Username != apptest.AdminName || calls.Items[1].Status != http.StatusCreated {
		t.Errorf("activity: %+v", calls.Items)
	}

	reader := connect(t, s, admin.Token("audit:read"))
	if some := tools(t, reader); !slices.Contains(some, "list_audit_events") || slices.Contains(some, "list_users") {
		t.Errorf("a token for the audit log sees %v", some)
	}
	if out, isErr := call(t, reader, "create_user", map[string]any{"body": newUser("eve", "admin")}); !isErr {
		t.Errorf("a hidden tool ran: %s", out)
	}

	// The settings narrow what every token may use.
	admin.Put(http.StatusOK, "/api/v1/settings/mcp", map[string]any{"read_only": true, "disabled_tools": []string{"get_version"}}, nil)
	some := tools(t, full)
	if slices.Contains(some, "create_user") || slices.Contains(some, "get_version") || !slices.Contains(some, "list_users") {
		t.Errorf("read-only, without get_version: %v", some)
	}
	if _, isErr := call(t, full, "create_user", map[string]any{"body": newUser("eve", "admin")}); !isErr {
		t.Error("a read-only server created a user")
	}
	var listed list[httpapi.MCPTool]
	admin.Want(http.StatusOK, "GET", "/api/v1/mcp-tools", nil, &listed)
	for _, tool := range listed.Items {
		if want := tool.Class == "read" && tool.Name != "get_version"; tool.Enabled != want {
			t.Errorf("listed as %+v", tool)
		}
	}
	// A browser session is not enough, and neither is nothing.
	admin.Want(http.StatusUnauthorized, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	h := s.Anonymous().Want(http.StatusUnauthorized, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if !strings.Contains(h.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("anonymous: %v", h)
	}
}
