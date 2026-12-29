package app_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// endAfterChange is a client whose stream ends once it was sent a change.
type endAfterChange struct {
	*httptest.ResponseRecorder
	end func()
}

func (w endAfterChange) Write(b []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(b)
	if bytes.Contains(w.Body.Bytes(), []byte("event: change")) {
		w.end()
	}
	return n, err
}

// A stream that has ended sends no more, also of the changes it has read
// already.
func TestEndedStreamSendsNoMore(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	token := issue(t, s.Admin(), "*", "*").Token
	ctx := store.System(t.Context(), "test")
	err := s.Store.Tx(ctx, "test.changes", func(tx *sqlitedb.Tx) error {
		for range 50 {
			if err := s.Store.Notify(ctx, tx, store.Change{Kind: "user", Action: "update", ID: "someone"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	defer end()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/changes?after=0", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := endAfterChange{httptest.NewRecorder(), end}

	s.Handler().ServeHTTP(w, r)

	if n := bytes.Count(w.Body.Bytes(), []byte("event: change")); w.Code != http.StatusOK || n != 1 {
		t.Errorf("answered %d with %d changes, want 1", w.Code, n)
	}
}
