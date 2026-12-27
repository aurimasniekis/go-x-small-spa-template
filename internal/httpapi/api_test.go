package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/mcpserver"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

// Check does not see a hidden operation: it is refused when called.
func TestHiddenOperationPastAdd(t *testing.T) {
	mux := http.NewServeMux()
	ops, err := httpapi.New(mux, "test")
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	h := func(context.Context, *struct{}) (*struct{}, error) { ran = true; return &struct{}{}, nil }
	huma.Register(ops.API(), huma.Operation{OperationID: "hidden", Method: http.MethodGet, Path: "/hidden", Hidden: true}, h)
	httpapi.Add(ops, huma.Operation{OperationID: "added", Method: http.MethodGet, Path: "/added"}, httpapi.Public(), h)
	if err := ops.Check(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/hidden": http.StatusForbidden, "/added": http.StatusNoContent} {
		ran = false
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, httpapi.Prefix+path, nil))
		if w.Code != want || ran != (want != http.StatusForbidden) {
			t.Errorf("%s: %d, ran %v", path, w.Code, ran)
		}
	}
}

// An operation without an x-mcp-tool gets the name that mcpserver would give it.
func TestToolNames(t *testing.T) {
	ops, err := httpapi.New(http.NewServeMux(), "test")
	if err != nil {
		t.Fatal(err)
	}
	h := func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil }
	for i, id := range []string{"listThings", "things.list", "get-item", "getHTTPThing2", "a__b.", "_Ünit v2", "Trailing-"} {
		httpapi.Add(ops, huma.Operation{OperationID: id, Method: http.MethodGet, Path: "/" + strconv.Itoa(i)}, httpapi.SignedIn(), h)
	}
	doc, err := json.Marshal(ops.API().OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	ours := map[string]string{}
	tools, err := mcpserver.FromOpenAPI(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		ours[tool.Path] = tool.Name
	}
	for _, item := range ops.API().OpenAPI().Paths {
		delete(item.Get.Extensions, mcpserver.ExtTool)
	}
	if doc, err = json.Marshal(ops.API().OpenAPI()); err != nil {
		t.Fatal(err)
	}
	if tools, err = mcpserver.FromOpenAPI(doc); err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if ours[tool.Path] != tool.Name {
			t.Errorf("%s: %q, mcpserver says %q", tool.Path, ours[tool.Path], tool.Name)
		}
	}
	if len(tools) != 7 {
		t.Errorf("%d tools", len(tools))
	}
}
