package store

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"
)

// A request that is canceled while its transaction begins must not leave the
// only connection for writing inside that transaction. Without the driver's
// correction this fails within a second or two.
func TestCanceledBegin(t *testing.T) {
	const span = 40 * time.Microsecond // around how long BEGIN takes
	nothing := func(*sqlitedb.Tx) error { return nil }
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			db, err := sqlitedb.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"), sqlitedb.WithDriver(driverName))
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = db.Close() }()
			end := time.Now().Add(3 * time.Second)
			for i := 0; time.Now().Before(end); i++ {
				ctx, cancel := context.WithCancel(t.Context())
				go func() {
					// Sleeping is not precise enough to hit the moment.
					for start := time.Now(); time.Since(start) < time.Duration(i)*100*time.Nanosecond%span; {
					}
					cancel()
				}()
				first := db.Tx(ctx, "canceled", nothing)
				cancel()
				if err := db.Tx(t.Context(), "next", nothing); err != nil {
					t.Errorf("after %v: %v", first, err)
					return
				}
			}
		})
	}
	wg.Wait()
}
