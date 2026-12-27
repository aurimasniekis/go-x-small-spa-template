package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"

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
