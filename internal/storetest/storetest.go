// Package storetest opens migrated databases for tests.
package storetest

import (
	"context"
	"log/slog"
	"testing"

	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/migrations"
)

//nolint:gochecknoglobals // one key for all test databases, so the template's keys open
var kek = keyring.GenerateKEK()

func wrapper() keyring.KeyWrapper {
	w, err := keyring.NewLocalWrapper(kek)
	if err != nil {
		panic(err)
	}
	return w
}

//nolint:gochecknoglobals // migrations run once per test binary
var template = sqlitetest.NewTemplate(func(ctx context.Context, db *sqlitedb.DB) error {
	_, err := store.New(ctx, db, wrapper(), slog.New(slog.DiscardHandler), nil)
	return err
})

// setupTx names the transactions store.New runs on every open to install
// the auth, account and key tables. The template already holds those tables, so each
// run only re-checks them, but it still runs a few dozen DDL statements under
// the write lock: about 20ms in a race build, and far more when the machine is
// loaded. That is setup the test did not choose and cannot shorten, so the
// slow-transaction guard skips these names and keeps checking everything else.
//
//nolint:gochecknoglobals // constant list
var setupTx = []string{"sqlstore.install", "sqlusers.install", "sqlkeystore.install"}

// Open returns an empty, migrated store that is closed with the test; extra
// are the migrations of modules.
//
// A write transaction that holds the write lock too long fails the test, as
// sqlitetest describes: 100ms, more with the race detector or with
// SQLITETEST_TX_MAX on a slow machine.
func Open(tb testing.TB, extra ...migrations.Set) *store.Store {
	tb.Helper()
	return open(tb, nil, extra)
}

// OpenWith is Open with options of the database, such as a commit fault or a
// busy retry from sqlitetest.
func OpenWith(tb testing.TB, opts ...sqlitetest.Option) *store.Store {
	tb.Helper()
	return open(tb, opts, nil)
}

func open(tb testing.TB, opts []sqlitetest.Option, extra []migrations.Set) *store.Store {
	tb.Helper()
	// The guard is there to find slow work inside a transaction. The first
	// commit of a database waits for the disk, which on a busy machine alone
	// takes longer than the limit, and a test has nothing to keep after a
	// power failure.
	db := template.Open(tb, append([]sqlitetest.Option{sqlitetest.Exempt(setupTx...),
		sqlitetest.With(sqlitedb.WithSynchronous(sqlitedb.SynchronousOff))}, opts...)...)
	s, err := store.New(tb.Context(), db, wrapper(), slog.New(slog.DiscardHandler), nil, extra...)
	if err != nil {
		tb.Fatal(err)
	}
	return s
}
