package app_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/mcpserver"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

// start runs app.New with one more declaration of operations.
func start(t *testing.T, add func(*httpapi.Operations)) error {
	t.Helper()
	o := app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: apptest.PasswordParams()}
	app.AddOperations(&o, add)
	a, err := app.New(t.Context(), config.Config{
		Data: config.Data{Dir: t.TempDir()}, Features: config.AllFeatures(),
		HTTP: config.HTTP{ExternalURL: "http://127.0.0.1:8080"},
	}, o)
	if err == nil {
		t.Cleanup(func() { _ = a.Close() })
	}
	return err
}

func nothing(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil }

func TestOperationWithoutRuleStopsStart(t *testing.T) {
	t.Parallel()
	op := huma.Operation{OperationID: "forgotten", Method: http.MethodGet, Path: "/forgotten"}
	if err := start(t, func(*httpapi.Operations) {}); err != nil {
		t.Fatal(err)
	}

	err := start(t, func(ops *httpapi.Operations) { huma.Register(ops.API(), op, nothing) })
	if err == nil || !strings.Contains(err.Error(), "without a rule") || !strings.Contains(err.Error(), "forgotten") {
		t.Errorf("an operation registered past Add: %v", err)
	}

	for name, c := range map[string]struct {
		rule httpapi.Rule
		want string
	}{
		"zero rule":           {httpapi.Rule{}, "has no rule"},
		"no permission":       {httpapi.Can(rbac.Permission{}), "has no rule"},
		"half a permission":   {httpapi.Can(rbac.Permission{Object: "users"}), "has no rule"},
		"colon in the object": {httpapi.Can(rbac.Permission{Object: "a:b", Action: "read"}), "has no colon"},
	} {
		t.Run(name, func(t *testing.T) { stops(t, op, c.rule, c.want) })
	}
	for name, value := range map[string]any{mcpserver.ExtClass: false, mcpserver.ExtTool: 42, mcpserver.ExtPermission: ""} {
		t.Run(name, func(t *testing.T) {
			own := op
			own.Extensions = map[string]any{name: value}
			stops(t, own, httpapi.SignedIn(), "must be a non-empty string")
		})
	}
}

// stops wants the start to panic when op is declared with rule.
func stops(t *testing.T, op huma.Operation, rule httpapi.Rule, want string) {
	t.Helper()
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, want) {
			t.Errorf("panic %q, want %q", msg, want)
		}
	}()
	_ = start(t, func(ops *httpapi.Operations) { httpapi.Add(ops, op, rule, nothing) })
}

// An application's own operations keep the class, name and permission of their
// tools. Their own permission never opens a tool to more than the rule.
func TestOwnOperationTools(t *testing.T) {
	t.Parallel()
	audit := rbac.Permission{Object: "audit", Action: "read"}
	add := func(ops *httpapi.Operations) {
		for _, o := range []struct {
			id   string
			rule httpapi.Rule
			ext  map[string]any
		}{
			{id: "listThings", rule: httpapi.SignedIn()},
			{id: "things.list", rule: httpapi.SignedIn()},
			{id: "list-own", rule: httpapi.SignedIn(), ext: map[string]any{mcpserver.ExtTool: "my_things"}},
			{id: "left-out", rule: httpapi.SignedIn(), ext: map[string]any{mcpserver.ExtClass: mcpserver.ClassExcluded}},
			{id: "sensitive", rule: httpapi.SignedIn(), ext: map[string]any{mcpserver.ExtClass: mcpserver.ClassSensitiveRead}},
			{id: "capital", rule: httpapi.SignedIn(), ext: map[string]any{mcpserver.ExtClass: "Write"}},
			{id: "narrowed", rule: httpapi.SignedIn(), ext: map[string]any{mcpserver.ExtPermission: "audit:read"}},
			{id: "ruled", rule: httpapi.Can(audit), ext: map[string]any{mcpserver.ExtPermission: "version:read"}},
		} {
			httpapi.Add(ops, huma.Operation{OperationID: o.id, Method: http.MethodGet, Path: "/own/" + o.id, Extensions: o.ext}, o.rule, nothing)
		}
	}
	s := apptest.NewWith(t, func(o *app.Options) { app.AddOperations(o, add) })
	admin := s.Admin()
	off := []string{"list_things", "things_list", "my_things"}
	admin.Put(http.StatusOK, "/api/v1/settings/mcp", map[string]any{"read_only": false, "disabled_tools": off}, nil)

	var listed list[httpapi.MCPTool]
	admin.Want(http.StatusOK, "GET", "/api/v1/mcp-tools", nil, &listed)
	tools := map[string]httpapi.MCPTool{}
	for _, tool := range listed.Items {
		tools[tool.Name] = tool
	}
	for _, want := range []httpapi.MCPTool{
		{Name: "list_things", Class: "read"},
		{Name: "things_list", Class: "read"},
		{Name: "my_things", Class: "read"},
		{Name: "sensitive", Class: "sensitive_read", Enabled: true},
		{Name: "capital", Class: "write", Enabled: true},
		{Name: "narrowed", Class: "read", Permission: "audit:read", Enabled: true},
		{Name: "ruled", Class: "read", Permission: "audit:read", Enabled: true},
	} {
		got := tools[want.Name]
		if got.Class != want.Class || got.Permission != want.Permission || got.Enabled != want.Enabled {
			t.Errorf("tool %s: %+v, want %+v", want.Name, got, want)
		}
	}
	if tool, ok := tools["left_out"]; ok {
		t.Errorf("an excluded operation is a tool: %+v", tool)
	}
}

// A session that lacks its second factor gets nowhere.
func TestSecondFactorMissing(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	a := &account{t: t, s: s, browser: s.Admin()}
	a.enable()
	c := s.Anonymous()
	c.Want(http.StatusOK, "POST", "/api/v1/auth/login", map[string]string{"username": apptest.AdminName, "password": apptest.AdminPassword}, nil)
	for _, path := range []string{"/api/v1/users", "/api/v1/version", "/api/v1/changes", "/metrics"} {
		var problem struct {
			Code string `json:"code"`
		}
		c.Want(http.StatusUnauthorized, "GET", path, nil, &problem)
		if problem.Code != "mfa_required" {
			t.Errorf("%s: code %q", path, problem.Code)
		}
	}
}

// Plain handlers ask what operations ask: no rule lets nobody in, not even who
// may do everything.
func TestGuardWithoutPermission(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	token := s.Admin().Token("*:*")
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for name, c := range map[string]struct {
		rule httpapi.Rule
		want int
	}{
		"signed in":         {httpapi.SignedIn(), http.StatusOK},
		"zero rule":         {httpapi.Rule{}, http.StatusForbidden},
		"half a permission": {httpapi.Can(rbac.Permission{Object: "users"}), http.StatusForbidden},
		"colon in object":   {httpapi.Can(rbac.Permission{Object: "a:b", Action: "read"}), http.StatusForbidden},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		app.Authenticate(s.App)(c.rule.Guard(ok)).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
	}
}

// A server that started has passed Check, and publishes the sign-in API, which
// is described beside the operations and not registered with them.
func TestPublishedDocumentHasSignIn(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/openapi.json", nil, &doc)
	for _, path := range []string{"/auth/login", "/auth/me", "/auth/tokens"} {
		if doc.Paths[path] == nil {
			t.Errorf("no %s in the published document", path)
		}
		if s.API.OpenAPI().Paths[path] != nil {
			t.Errorf("%s is registered with the API", path)
		}
	}
}

// Clients and the disabled_tools setting know tools by name. A built-in
// operation keeps its tool, class and permission: testdata/mcp_tools.txt lists
// them. Change a line there only on purpose, and take out the line of an
// operation that the application no longer has.
func TestMCPToolNames(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	var listed list[httpapi.MCPTool]
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/mcp-tools", nil, &listed)
	tools := map[string]httpapi.MCPTool{}
	for _, tool := range listed.Items {
		tools[tool.Name] = tool
	}
	operations := map[string]bool{}
	for _, item := range s.API.OpenAPI().Paths {
		for _, op := range []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Patch} {
			if op != nil {
				operations[op.OperationID] = true
			}
		}
	}
	golden, err := os.ReadFile("testdata/mcp_tools.txt")
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for line := range strings.Lines(string(golden)) {
		f := strings.Fields(line)
		if len(f) != 4 || f[0] == "#" {
			continue
		}
		compared++
		id, name, class, permission := f[0], f[1], f[2], strings.TrimPrefix(f[3], "-")
		if !operations[id] {
			t.Errorf("%s is listed, but there is no such operation", id)
			continue
		}
		if class == "excluded" {
			if tool, ok := tools[strings.ReplaceAll(id, "-", "_")]; ok {
				t.Errorf("%s is a tool: %+v", id, tool)
			}
			continue
		}
		if tool, ok := tools[name]; !ok || tool.Class != class || tool.Permission != permission {
			t.Errorf("%s: tool %+v, want %s %s %q", id, tool, name, class, permission)
		}
	}
	if compared == 0 {
		t.Error("nothing compared")
	}
}
