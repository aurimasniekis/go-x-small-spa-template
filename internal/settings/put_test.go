package settings

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// auditTest is a section with one secret, for Put.
type auditTest struct {
	Host       string `json:"host"`
	Token      string `json:"token,omitempty"`
	ClearToken bool   `json:"clear_token,omitempty"`
	HasToken   bool   `json:"has_token"`
}

// A change whose transaction is tried again names each field once in its audit
// entry: every try starts from the secrets, not from the names of the last try.
func TestPutTriedAgainNamesFieldsOnce(t *testing.T) {
	var failed atomic.Bool
	st := storetest.OpenWith(t, sqlitetest.CommitFault(func(name string) error {
		if name == "settings.update" && !failed.Swap(true) {
			return sqlitetest.Busy()
		}
		return nil
	}))
	var tries [][]string
	st.OnRecord(func(_ context.Context, _ *sqlitedb.Tx, c store.Change) error {
		if c.Kind == "settings" {
			names, _ := c.Details["changed"].([]string)
			tries = append(tries, names)
		}
		return nil
	})
	section := Define("audit_test", "Audit test", func() auditTest { return auditTest{Host: "a"} }, nil,
		func(s *auditTest) []Secret { return []Secret{{"token", &s.Token, &s.ClearToken, &s.HasToken}} })

	ctx := store.System(t.Context(), "test")
	if _, err := section.Put(ctx, st, auditTest{Host: "b", Token: "secret"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(tries) != 2 {
		t.Fatalf("the transaction ran %d times, want 2 (one busy commit, then a retry)", len(tries))
	}
	want := []string{"host", "token"}
	for i, names := range tries {
		if !slices.Equal(names, want) {
			t.Errorf("try %d names %q, want %q", i+1, names, want)
		}
	}
}
