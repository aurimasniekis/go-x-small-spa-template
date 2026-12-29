package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// A module's worker writes with the context it is given, as the module.
func TestWorkerMayWrite(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	wrote := make(chan error, 1)
	app.AddWorker(s.App, "sync", func(ctx context.Context) {
		wrote <- s.Store.Tx(ctx, "test.worker", func(tx *sqlitedb.Tx) error {
			return s.Store.Record(ctx, tx, store.Change{Kind: "test", Action: "worker", ID: "1"})
		})
	})
	s.Work()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the worker did not run")
	}
	page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "test.worker"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 {
		t.Fatalf("recorded %d events", len(page.Records))
	}
	if a := page.Records[0].Event.Actor; a.Kind != "system" || a.ID != "sync" {
		t.Errorf("actor %+v", a)
	}
}
