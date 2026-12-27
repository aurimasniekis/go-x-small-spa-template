package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/sqlbackup"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

var quiet = slog.New(slog.DiscardHandler)

// running opens a database as serve does, and returns its path.
func running(t *testing.T) (*store.Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "starter.db")
	kw, err := keyring.NewLocalWrapper(keyring.GenerateKEK())
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), dbPath, kw, quiet, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dbPath
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestBackupBesideRunningStore(t *testing.T) {
	st, dbPath := running(t)
	if _, err := st.Write().ExecContext(t.Context(), "CREATE TABLE backup_probe (n INTEGER)"); err != nil {
		t.Fatal(err)
	}

	// The server keeps writing while the backups are taken.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writerErr error
	var inserts atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := st.Write().ExecContext(t.Context(), "INSERT INTO backup_probe VALUES (1)"); err != nil {
					writerErr = err
					return
				}
				inserts.Add(1)
			}
		}
	}()
	defer func() {
		close(stop)
		wg.Wait()
		if writerErr != nil {
			t.Errorf("the writer failed while backups ran: %v", writerErr)
		}
		if inserts.Load() == 0 {
			t.Error("no insert happened while the backups ran")
		}
	}()

	dir := filepath.Join(t.TempDir(), "backups")
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var last string
	var err error
	for i := range 5 {
		last, err = store.Backup(t.Context(), dbPath, dir, 3, start.Add(time.Duration(i)*time.Second), quiet)
		if err != nil {
			t.Fatalf("backup %d: %v", i, err)
		}
	}

	want := []string{}
	for _, s := range []string{"07", "08", "09"} {
		name := "starter-20260102T0304" + s + ".000Z.db"
		want = append(want, name, name+".manifest.json")
	}
	if got := names(t, dir); !slices.Equal(got, want) {
		t.Fatalf("kept %v, want %v", got, want)
	}
	if filepath.Base(last) != want[4] {
		t.Errorf("returned %s, want %s", last, want[4])
	}
	for path, mode := range map[string]os.FileMode{dir: 0o700, last: 0o600, sqlbackup.ManifestPath(last): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %v, %v; want %v", filepath.Base(path), fi.Mode().Perm(), err, mode)
		}
	}
	man, err := sqlbackup.ReadManifest(last)
	if err != nil || man.SchemaVersion < 1 {
		t.Errorf("manifest %+v, %v", man, err)
	}
	if sound, err := store.CheckBackup(t.Context(), last); !sound || err != nil {
		t.Errorf("the newest backup does not check: %v", err)
	}

	cp, err := sql.Open("sqlite", "file:"+last+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	var rows int
	if err := cp.QueryRow("SELECT count(*) FROM backup_probe").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows == 0 {
		t.Error("the copy holds none of the rows written before it")
	}
}

// The data directory of the default configuration is a relative path.
func TestBackupRelativePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	kw, err := keyring.NewLocalWrapper(keyring.GenerateKEK())
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), "data/starter.db", kw, quiet, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	path, err := store.Backup(t.Context(), "data/starter.db", "data/backups", 1, time.Now(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join("data", "backups", "old.db")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bare, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, bare} {
		if sound, err := store.CheckBackup(t.Context(), p); !sound || err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// What a run that died left behind goes after a day.
func TestBackupPartialFiles(t *testing.T) {
	_, dbPath := running(t)
	dir := t.TempDir()
	now := time.Now()
	stale, fresh := filepath.Join(dir, ".partial-1"), filepath.Join(dir, ".partial-2")
	for _, p := range []string{stale, fresh} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "database"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(stale, "database"), stale} {
		at := now.Add(-25 * time.Hour)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Backup(t.Context(), dbPath, dir, 3, now, quiet); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); len(got) != 3 || got[0] != ".partial-2" {
		t.Errorf("left %v", got)
	}
}

func TestBackupPruneLeavesOtherFiles(t *testing.T) {
	_, dbPath := running(t)
	dir := t.TempDir()
	// A file of another kind, and copies without a manifest: what older
	// versions wrote, and one somebody copied without it.
	others := []string{"notes.txt", "starter-20250101T000000Z.db", "starter-20250101T000000.000Z.db"}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range 3 {
		if _, err := store.Backup(t.Context(), dbPath, dir, 1, now.Add(time.Duration(i)*time.Minute), quiet); err != nil {
			t.Fatal(err)
		}
	}
	want := append([]string{"starter-20260102T030605.000Z.db", "starter-20260102T030605.000Z.db.manifest.json"}, others...)
	slices.Sort(want)
	if got := names(t, dir); !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	if _, err := store.Backup(t.Context(), dbPath, dir, 0, now, quiet); err == nil {
		t.Error("keep 0 accepted")
	}
}

// damaged writes a database and then overwrites its later pages.
type damaged struct{}

func (damaged) Snapshot(ctx context.Context, dst string) error {
	db, err := sql.Open("sqlite", dst)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE t (x TEXT);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 500)
		INSERT INTO t SELECT printf('%0200d', i) FROM n`)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		return err
	}
	for i := len(b) / 2; i < len(b); i++ {
		b[i] = 0xa5
	}
	return os.WriteFile(dst, b, 0o600)
}

func TestDamagedBackupLeavesNothing(t *testing.T) {
	_, dbPath := running(t)
	dir := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range 2 {
		if _, err := store.Backup(t.Context(), dbPath, dir, 2, now.Add(time.Duration(i)*time.Minute), quiet); err != nil {
			t.Fatal(err)
		}
	}
	before := names(t, dir)
	path, err := store.BackupFrom(t.Context(), damaged{}, dir, 1, now.Add(time.Hour), quiet)
	if !errors.Is(err, sqlbackup.ErrIntegrity) || path != "" {
		t.Errorf("got %q, %v", path, err)
	}
	if got := names(t, dir); !slices.Equal(got, before) {
		t.Errorf("left %v, want %v", got, before)
	}
}

// The manifest says that a copy is finished and checked, so a run that is
// killed during the check must not leave one. go-x logs when it wrote it.
func TestDamagedBackupNeverGetsAManifest(t *testing.T) {
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	_, err := store.BackupFrom(t.Context(), damaged{}, t.TempDir(), 1, time.Now(), log)
	if !errors.Is(err, sqlbackup.ErrIntegrity) {
		t.Fatal(err)
	}
	if strings.Contains(logged.String(), "backup written") {
		t.Errorf("the manifest was written before the check:\n%s", logged.String())
	}
}

// After the clock went back, the copy just made is not the newest by time.
func TestBackupKeepsNewCopyWhenClockWentBack(t *testing.T) {
	_, dbPath := running(t)
	dir := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later, err := store.Backup(t.Context(), dbPath, dir, 1, now.Add(time.Hour), quiet)
	if err != nil {
		t.Fatal(err)
	}
	made, err := store.Backup(t.Context(), dbPath, dir, 1, now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{made, later} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}
