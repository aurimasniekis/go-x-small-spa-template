package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// A write says whose it is: a context that names neither a caller nor the
// server is refused, so that no change skips the confirmation by losing its
// context.
func TestTxNeedsToKnowWhoWrites(t *testing.T) {
	st := storetest.Open(t)
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		allowed bool
	}{
		{"fresh", context.Background(), false},
		{"actor only", store.WithActor(context.Background(), audit.Actor{Kind: "system", ID: "x"}), false},
		{"permissions only", store.Require(context.Background()), false},
		{"server", store.System(context.Background(), "test"), true},
		{"unconfirmed", store.Unconfirmed(context.Background()), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran := false
			err := st.Tx(tc.ctx, "test.write", func(*sqlitedb.Tx) error {
				ran = true
				return nil
			})
			if ran != tc.allowed || (err == nil) != tc.allowed {
				t.Fatalf("wrote %v, error %v", ran, err)
			}
			if tc.allowed {
				return
			}
			for _, name := range []string{"httpapi.Add", "terralink.Allow", "store.System", "store.Unconfirmed", "public operation"} {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("%q does not name %s", err, name)
				}
			}
			if errors.Is(err, store.ErrAccessEnded) || errors.Is(err, store.ErrNotAllowed) {
				t.Errorf("a mistake of the program is answered as the caller's: %v", err)
			}
		})
	}
}
