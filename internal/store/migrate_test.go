package store_test

import (
	"database/sql"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/keyring"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/migrations"
)

func wrapper(t *testing.T, fill byte) keyring.KeyWrapper {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = fill
	}
	w, err := keyring.NewLocalWrapper(key)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func set(table string, files map[string]string) migrations.Set {
	fs := fstest.MapFS{}
	for name, body := range files {
		fs[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return migrations.Set{Table: table, Files: fs}
}

// Every set counts its own versions, a later start applies only what is new,
// and the data survives.
func TestMigrationSets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "app.db")
	open := func(extra ...migrations.Set) *store.Store {
		t.Helper()
		s, err := store.Open(t.Context(), path, wrapper(t, 1), slog.New(slog.DiscardHandler), nil, extra...)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	one := map[string]string{"0001_things.sql": `CREATE TABLE things (id INTEGER PRIMARY KEY, user_id TEXT REFERENCES users (id)) STRICT;`}
	s := open(set("things_migrations", one))
	if err := sqlusers.Verify(t.Context(), s.DB, store.AccountTables()); err != nil {
		t.Error(err)
	}
	if _, err := s.Write().ExecContext(t.Context(), `INSERT INTO things (id) VALUES (7)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	one["0002_name.sql"] = `ALTER TABLE things ADD COLUMN name TEXT NOT NULL DEFAULT 'x';`
	s = open(set("things_migrations", one))
	var name string
	if err := s.Read().QueryRowContext(t.Context(), `SELECT name FROM things WHERE id = 7`).Scan(&name); err != nil || name != "x" {
		t.Errorf("after the second migration: %q %v", name, err)
	}
	rows, err := s.Read().QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE '%\_migrations' ESCAPE '\' ORDER BY name`)
	tables, err := store.Collect(rows, err, func(r *sql.Rows) (n string, err error) { err = r.Scan(&n); return n, err })
	// The application's own appears with its first migration.
	tables = slices.DeleteFunc(tables, func(n string) bool { return n == "app_migrations" })
	if want := []string{"schema_migrations", "things_migrations"}; err != nil || !slices.Equal(tables, want) {
		t.Errorf("history tables: %v %v", tables, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	copies, _ := filepath.Glob(filepath.Join(store.SnapshotDir(path), "*"))
	if len(copies) == 0 {
		t.Error("no snapshot was made before the migration")
	}

	// A changed migration and another master key are refused.
	one["0001_things.sql"] += "\n-- edited"
	if s, err := store.Open(t.Context(), path, wrapper(t, 1), slog.New(slog.DiscardHandler), nil, set("things_migrations", one)); err == nil {
		_ = s.Close()
		t.Error("an edited migration was accepted")
	}
	delete(one, "0002_name.sql")
	if s, err := store.Open(t.Context(), path, wrapper(t, 2), slog.New(slog.DiscardHandler), nil); err == nil {
		_ = s.Close()
		t.Error("another master key was accepted")
	}
}
