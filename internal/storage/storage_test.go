package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// old writes a file of size bytes that is days old.
func old(t *testing.T, path string, size, days int) {
	t.Helper()
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().AddDate(0, 0, -days)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

type entry struct {
	Count      int64 `json:"count"`
	Bytes      int64 `json:"bytes"`
	Incomplete bool  `json:"incomplete"`
	Outcome    audit.Outcome
}

// recorded are the cleanups in the audit log.
func recorded(t *testing.T, st *store.Store) []entry {
	t.Helper()
	page, err := st.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup", Oldest: true})
	if err != nil {
		t.Fatal(err)
	}
	out := []entry{}
	for _, r := range page.Records {
		var e entry
		raw, err := json.Marshal(r.Event.Details)
		if err == nil {
			err = json.Unmarshal(raw, &e)
		}
		if err != nil {
			t.Fatal(err)
		}
		e.Outcome = r.Event.Outcome
		out = append(out, e)
	}
	return out
}

// A caller that hangs up once something is removed does not take the record of
// it along.
func TestCleanupIsRecordedAfterHangUp(t *testing.T) {
	st := storetest.Open(t)
	dir := t.TempDir()
	old(t, filepath.Join(dir, "a.db"), 3, 30)
	old(t, filepath.Join(dir, "b.db"), 5, 1)
	files := storage.Files(dir, ".db", "files", "Files", "")
	rows := storage.Table{Name: "audit_events", Time: "at", Bytes: "1"}.Category(st, "rows", "Rows", "")
	rows.Clean = func(context.Context, time.Time) (storage.Amount, error) {
		return storage.Amount{Count: 2, Bytes: 7}, nil
	}
	for i, c := range []storage.Category{files, rows} {
		ctx, hangUp := context.WithCancel(store.System(t.Context(), "test"))
		defer hangUp()
		clean := c.Clean
		c.Clean = func(ctx context.Context, before time.Time) (storage.Amount, error) {
			defer hangUp()
			return clean(ctx, before)
		}
		// The answer goes to nobody, so its error does not matter.
		_, _ = storage.New(st, dir, []storage.Category{c}).Cleanup(ctx, c.ID, 7, false)
		want := []entry{{Count: 1, Bytes: 3, Outcome: audit.OutcomeSuccess}, {Count: 2, Bytes: 7, Outcome: audit.OutcomeSuccess}}[:i+1]
		if got := recorded(t, st); len(got) != len(want) || got[i] != want[i] {
			t.Fatalf("%s: recorded %+v, want %+v", c.ID, got, want)
		}
	}
}

// A removal that fails halfway records what went before it.
func TestCleanupIsRecordedWhenItFailsHalfway(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes files from a read-only directory too")
	}
	st := storetest.Open(t)
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	old(t, filepath.Join(dir, "a.db"), 3, 30)
	old(t, filepath.Join(locked, "b.db"), 5, 20)
	old(t, filepath.Join(dir, "c.db"), 1, 1)
	if err := os.Chmod(locked, 0o500); err != nil { //nolint:gosec // a directory
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // a directory

	svc := storage.New(st, dir, []storage.Category{storage.Files(dir, ".db", "files", "Files", "")})
	ctx := store.System(t.Context(), "test")
	if _, err := svc.Cleanup(ctx, "files", 7, false); err == nil {
		t.Fatal("the failed removal is not reported")
	}
	want := entry{Count: 1, Bytes: 3, Incomplete: true, Outcome: audit.OutcomeFailure}
	if got := recorded(t, st); len(got) != 1 || got[0] != want {
		t.Fatalf("recorded %+v, want %+v", got, want)
	}
	// One that removes nothing fails all the same, and the log says so.
	if _, err := svc.Cleanup(ctx, "files", 7, false); err == nil {
		t.Fatal("the failed removal is not reported")
	}
	want = entry{Incomplete: true, Outcome: audit.OutcomeFailure}
	if got := recorded(t, st); len(got) != 2 || got[1] != want {
		t.Errorf("recorded %+v, want then %+v", got, want)
	}
}

// Files are removed once, also when the transaction they go in is tried again,
// and the answer and the audit log still say what went.
func TestFileCleanupTriedAgain(t *testing.T) {
	categories := map[string]func(*store.Store, string) storage.Category{
		"files": func(_ *store.Store, dir string) storage.Category {
			return storage.Files(dir, ".db", "files", "Files", "")
		},
		"backups": func(st *store.Store, dir string) storage.Category {
			return storage.Backups(st, dir, "backups", "Backups", "")
		},
	}
	for name, category := range categories {
		for _, halfway := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s halfway=%t", name, halfway), func(t *testing.T) {
				if halfway && os.Geteuid() == 0 {
					t.Skip("root removes files from a read-only directory too")
				}
				dir := t.TempDir()
				locked := filepath.Join(dir, "locked")
				if err := os.Mkdir(locked, 0o700); err != nil {
					t.Fatal(err)
				}
				first := filepath.Join(dir, "a.db")
				old(t, first, 3, 30)
				old(t, filepath.Join(locked, "b.db"), 5, 20)
				old(t, filepath.Join(dir, "c.db"), 1, 1)
				want := entry{Count: 2, Bytes: 8, Outcome: audit.OutcomeSuccess}
				if halfway {
					if err := os.Chmod(locked, 0o500); err != nil { //nolint:gosec // a directory
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // a directory
					want = entry{Count: 1, Bytes: 3, Incomplete: true, Outcome: audit.OutcomeFailure}
				}
				// The commit that is busy is the first after a file went.
				var busy atomic.Bool
				st := storetest.OpenWith(t, sqlitetest.CommitFault(func(tx string) error {
					if _, err := os.Stat(first); tx == "storage.cleanup" && errors.Is(err, fs.ErrNotExist) && !busy.Swap(true) {
						return sqlitetest.Busy()
					}
					return nil
				}))

				c := category(st, dir)
				svc := storage.New(st, dir, []storage.Category{c})
				res, err := svc.Cleanup(store.System(t.Context(), "test"), c.ID, 7, false)
				if !busy.Load() {
					t.Fatal("no commit was busy")
				}
				if (err != nil) != halfway || res.Count != want.Count || res.Bytes != want.Bytes {
					t.Errorf("answered %+v, error %v, want %+v", res, err, want)
				}
				if got := recorded(t, st); len(got) != 1 || got[0] != want {
					t.Errorf("recorded %+v, want %+v", got, want)
				}
			})
		}
	}
}

// Rows are removed in one transaction: when it fails, nothing went.
func TestFailedTableCleanupRemovedNothing(t *testing.T) {
	st := storetest.Open(t)
	ctx := store.System(t.Context(), "test")
	err := st.Tx(ctx, "test.setup", func(tx *sqlitedb.Tx) error {
		for _, q := range []string{
			`CREATE TABLE things (at INTEGER NOT NULL)`,
			`INSERT INTO things (at) VALUES (1)`,
			`CREATE TRIGGER keep BEFORE DELETE ON things BEGIN SELECT RAISE(ABORT, 'kept'); END`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c := storage.Table{Name: "things", Time: "at", Bytes: "1"}.Category(st, "things", "Things", "")
	res, err := storage.New(st, t.TempDir(), []storage.Category{c}).Cleanup(ctx, "things", 1, false)
	if err == nil || res.Count != 0 {
		t.Errorf("removed %+v, error %v", res, err)
	}
	want := entry{Incomplete: true, Outcome: audit.OutcomeFailure}
	if got := recorded(t, st); len(got) != 1 || got[0] != want {
		t.Errorf("recorded %+v, want %+v", got, want)
	}
}

// The start is in the log before anything goes. When it cannot be written,
// nothing is removed.
func TestCleanupStartIsRecordedFirst(t *testing.T) {
	st := storetest.Open(t)
	ctx := store.System(t.Context(), "test")
	dir := t.TempDir()
	old(t, filepath.Join(dir, "a.db"), 3, 30)
	old(t, filepath.Join(dir, "b.db"), 5, 1)
	files := storage.Files(dir, ".db", "files", "Files", "")
	rows := storage.Table{Name: "audit_events", Time: "at", Bytes: "1"}.Category(st, "rows", "Rows", "")

	var started []string // the targets of the entries of a start, when Clean ran
	for _, c := range []*storage.Category{&files, &rows} {
		c.Clean = func(context.Context, time.Time) (storage.Amount, error) {
			page, err := st.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup_start"})
			for _, r := range page.Records {
				started = append(started, r.Event.Target.ID+" by "+r.Event.Actor.ID)
			}
			return storage.Amount{}, err
		}
	}
	svc := storage.New(st, dir, []storage.Category{files, rows})
	if _, err := svc.Cleanup(ctx, "files", 7, false); err != nil {
		t.Fatal(err)
	}
	if len(started) != 1 || started[0] != "files by test" {
		t.Fatalf("started: %q", started)
	}

	err := st.Tx(ctx, "test.setup", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER no_start BEFORE INSERT ON audit_events
			WHEN new.action = 'storage.cleanup_start' BEGIN SELECT RAISE(ABORT, 'no entry'); END`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	started = nil
	for _, id := range []string{"files", "rows"} {
		if _, err := svc.Cleanup(ctx, id, 7, false); err == nil || started != nil {
			t.Errorf("%s: cleaned without an entry: %q, %v", id, started, err)
		}
	}
}
