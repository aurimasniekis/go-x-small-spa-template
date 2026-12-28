package publish

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// A test whose transaction is tried again waits for no delivery once it is
// answered, also not for the one of the try that was rolled back.
func TestWebhookTestTriedAgainForgetsEveryDelivery(t *testing.T) {
	var busy atomic.Bool
	st := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
		if name == "webhook.test" && !busy.Swap(true) {
			return sqlitetest.Busy()
		}
		return nil
	}))
	ctx, hangUp := context.WithCancel(store.System(t.Context(), "test"))
	defer hangUp()
	w, err := NewWebhooks(ctx, st, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := w.Create(ctx, WebhookInput{Name: "hook", URL: "https://example.com/hook", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	tries := 0
	st.OnRecord(func(_ context.Context, tx *sqlitedb.Tx, c store.Change) error {
		if c.Action == "test" {
			tries++
			// Nothing sends here: hang up instead of waiting for an attempt.
			tx.AfterCommit(hangUp)
		}
		return nil
	})

	if _, err := w.Test(ctx, h.ID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if tries != 2 {
		t.Fatalf("the transaction ran %d times, want 2 (one busy commit, then a retry)", tries)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.waiting) != 0 {
		t.Errorf("still waiting for %d deliveries", len(w.waiting))
	}
}
