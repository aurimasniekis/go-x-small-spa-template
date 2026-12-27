//go:build !race

// The race detector gets a wider limit, so this holds only without it.

package storetest_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// failures keeps what the guard reports instead of failing the test.
type failures struct {
	testing.TB
	got []string
}

func (f *failures) Errorf(format string, args ...any) {
	f.got = append(f.got, fmt.Sprintf(format, args...))
}

func TestSlowWorkInATransactionFails(t *testing.T) {
	t.Setenv("SQLITETEST_TX_MAX", "") // the limit of a normal run
	f := &failures{TB: t}
	st := storetest.Open(f)
	err := st.DB.Tx(t.Context(), "test.slow", func(*sqlitedb.Tx) error {
		time.Sleep(300 * time.Millisecond) // such as hashing a password
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 1 || !strings.Contains(f.got[0], "test.slow") {
		t.Errorf("the guard reported %q", f.got)
	}
}
