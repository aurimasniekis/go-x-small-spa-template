package publish

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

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

// A retry whose transaction is tried again counts the attempts of its own try
// only. The try that was rolled back had seen the delivery on its way.
func TestWebhookRetryTriedAgainCountsFromZero(t *testing.T) {
	var busy atomic.Bool
	var commits atomic.Int32
	var st *store.Store
	st = storetest.OpenWith(t,
		sqlitetest.CommitFault(func(name string) error {
			if name == "webhook.retry" {
				commits.Add(1)
				if !busy.Swap(true) {
					return sqlitetest.Busy()
				}
			}
			return nil
		}),
		sqlitetest.BusyRetry(func(name string, _ int, _ error) {
			if name == "webhook.retry" {
				// The next try finds the delivery waiting, not on its way.
				if _, err := st.Write().ExecContext(t.Context(), `UPDATE webhook_deliveries SET state = 'pending' WHERE state = 'sending'`); err != nil {
					t.Error(err)
				}
			}
		}),
	)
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
	st.OnRecord(func(tctx context.Context, tx *sqlitedb.Tx, c store.Change) error {
		switch c.Action {
		case "test":
			// Nothing sends here: hang up instead of waiting for an attempt.
			tx.AfterCommit(hangUp)
		case "retry":
			// The attempt that the retry sends is recorded, as the worker does.
			if _, err := tx.ExecContext(tctx, `UPDATE webhook_deliveries SET attempts = 1 WHERE state = 'pending'`); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := w.Test(ctx, h.ID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	var id string
	if err := st.Write().QueryRowContext(t.Context(), `SELECT id FROM webhook_deliveries`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// On its way with two attempts that ended: the first try of the retry sees this.
	if _, err := st.Write().ExecContext(t.Context(), `UPDATE webhook_deliveries SET state = 'sending', attempts = 2 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	retryCtx, cancel := context.WithTimeout(store.System(t.Context(), "test"), 5*time.Second)
	defer cancel()
	// Without the fix the answer waits for three attempts, and runs out of time.
	if _, err := w.Retry(retryCtx, id); err != nil {
		t.Fatalf("the answer waited for attempts of a try that was rolled back: %v", err)
	}
	if n := commits.Load(); n != 2 {
		t.Fatalf("the transaction committed %d times, want 2 (one busy commit, then a retry)", n)
	}
}
