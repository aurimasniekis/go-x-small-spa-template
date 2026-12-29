package app_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Naming the server as the actor does not take a request's caller out of the
// confirmation.
func TestSystemDoesNotStandInForCaller(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	raw := issue(t, s.Admin(), "*", "*").Token
	ran := false
	var err error
	h := app.OnlyAuthenticate(s.App)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		err = s.Store.Tx(store.System(r.Context(), "test"), "test.write", func(*sqlitedb.Tx) error {
			ran = true
			return nil
		})
	}))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if err == nil || ran {
		t.Errorf("wrote %v, error %v", ran, err)
	}
}

// A public operation requires nothing, also of a signed-in caller, so the
// refusal has to say what to do instead.
func TestRefusalHelpsInPublicOperation(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	raw := issue(t, s.Admin(), "*", "*").Token
	var err error
	h := app.Authenticate(s.App)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		err = s.Store.Tx(r.Context(), "test.write", func(*sqlitedb.Tx) error { return nil })
	}))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if err == nil || !strings.Contains(err.Error(), "public operation") || !strings.Contains(err.Error(), "store.Unconfirmed") {
		t.Errorf("error %v", err)
	}
}
