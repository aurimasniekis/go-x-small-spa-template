package scheduler_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// A job writes with the context it is given, on its schedule and when someone
// starts it.
func TestJobsMayWrite(t *testing.T) {
	st := storetest.Open(t)
	for name, every := range map[string]time.Duration{"scheduled": 10 * time.Millisecond, "started": time.Hour} {
		t.Run(name, func(t *testing.T) {
			wrote := make(chan error, 1)
			s, err := scheduler.New(st, slog.New(slog.DiscardHandler), scheduler.Job{Name: "write", Every: every,
				Run: func(ctx context.Context) error {
					err := st.Tx(ctx, "test.job", func(*sqlitedb.Tx) error { return nil })
					select {
					case wrote <- err:
					default:
					}
					return err
				}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- s.Run(ctx) }()
			defer func() {
				stop()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			s.Ready(ctx)
			if name == "started" {
				if _, err := s.Trigger(store.System(t.Context(), "test"), "write"); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-wrote:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the job did not run")
			}
		})
	}
}
