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

	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

// start runs app.New with one more declaration of operations.
func start(t *testing.T, add func(*httpapi.Operations)) error {
	t.Helper()
	cheap := password.OWASPMinimumParams()
	o := app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: &cheap}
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
	op := huma.Operation{OperationID: "forgotten", Method: http.MethodGet, Path: "/forgotten"}
	if err := start(t, func(*httpapi.Operations) {}); err != nil {
		t.Fatal(err)
	}

	err := start(t, func(ops *httpapi.Operations) { huma.Register(ops.API(), op, nothing) })
	if err == nil || !strings.Contains(err.Error(), "without a rule") || !strings.Contains(err.Error(), "forgotten") {
		t.Errorf("an operation registered past Add: %v", err)
	}

	for name, rule := range map[string]httpapi.Rule{
		"zero rule": {}, "no permission": httpapi.Can(rbac.Permission{}), "half a permission": httpapi.Can(rbac.Permission{Object: "users"}),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, "has no rule") {
					t.Errorf("panic %q", msg)
				}
			}()
			_ = start(t, func(ops *httpapi.Operations) { httpapi.Add(ops, op, rule, nothing) })
		})
	}
}

// Plain handlers ask what operations ask: no rule lets nobody in, not even who
// may do everything.
func TestGuardWithoutPermission(t *testing.T) {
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
// them. Change a line there only on purpose.
func TestMCPToolNames(t *testing.T) {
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
		if len(f) != 4 || f[0] == "#" || !operations[f[0]] { // not every application has every operation
			continue
		}
		compared++
		id, name, class, permission := f[0], f[1], f[2], strings.TrimPrefix(f[3], "-")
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
