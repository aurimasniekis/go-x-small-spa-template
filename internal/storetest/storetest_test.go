//go:build !race

// The race detector gets a wider limit, so this holds only without it.

package storetest_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/password"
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
	// One hash with the default cost takes about the limit: less on a fast
	// machine. Four times the passes fail on any machine.
	params := password.DefaultParams()
	params.Time *= 4
	hasher, err := password.New(password.WithParams(params))
	if err != nil {
		t.Fatal(err)
	}
	for name, work := range map[string]func() error{
		"waiting": func() error {
			time.Sleep(300 * time.Millisecond)
			return nil
		},
		"hashing a password": func() error {
			_, err := hasher.Hash(t.Context(), "correct horse battery staple")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SQLITETEST_TX_MAX", "") // the limit of a normal run
			f := &failures{TB: t}
			st := storetest.Open(f)
			if err := st.DB.Tx(t.Context(), "test.slow", func(*sqlitedb.Tx) error { return work() }); err != nil {
				t.Fatal(err)
			}
			if len(f.got) != 1 || !strings.Contains(f.got[0], "test.slow") {
				t.Errorf("the guard reported %q", f.got)
			}
		})
	}
}
