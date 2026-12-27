package storage_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlbackup"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

// copies is a backup directory with its category.
type copies struct {
	t   *testing.T
	st  *store.Store
	dir string
}

func newCopies(t *testing.T) copies {
	t.Helper()
	return copies{t: t, st: storetest.Open(t), dir: t.TempDir()}
}

// make takes a backup days ago and returns its path.
func (c copies) make(days int) string {
	c.t.Helper()
	at := time.Now().AddDate(0, 0, -days)
	path, err := store.Backup(c.t.Context(), c.st.Path(), c.dir, 100, at, slog.New(slog.DiscardHandler))
	if err != nil {
		c.t.Fatal(err)
	}
	c.age(path, days)
	return path
}

func (c copies) age(path string, days int) {
	c.t.Helper()
	at := time.Now().AddDate(0, 0, -days)
	if err := os.Chtimes(path, at, at); err != nil {
		c.t.Fatal(err)
	}
}

// bare takes a backup and drops its manifest, as older versions wrote them.
func (c copies) bare(name string, days int) string {
	c.t.Helper()
	from := c.make(days)
	path := filepath.Join(c.dir, name)
	if err := os.Rename(from, path); err != nil {
		c.t.Fatal(err)
	}
	if err := os.Remove(sqlbackup.ManifestPath(from)); err != nil {
		c.t.Fatal(err)
	}
	return path
}

func (c copies) damage(path string) {
	c.t.Helper()
	at, err := os.Stat(path)
	if err != nil {
		c.t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		c.t.Fatal(err)
	}
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(path, b, 0o600); err != nil {
		c.t.Fatal(err)
	}
	if err := os.Chtimes(path, at.ModTime(), at.ModTime()); err != nil {
		c.t.Fatal(err)
	}
}

// cleanup runs a dry run and then the cleanup, which have to agree, and
// returns the files that are left.
func (c copies) cleanup(removed int64) []string {
	c.t.Helper()
	svc := storage.New(c.st, c.dir, []storage.Category{storage.Backups(c.st, c.dir, "backups", "Backups", "")})
	ctx := store.System(c.t.Context(), "test")
	before := c.files()
	var bytes [2]int64
	for i, dry := range []bool{true, false} {
		res, err := svc.Cleanup(ctx, "backups", 0, dry)
		if err != nil {
			c.t.Fatal(err)
		}
		if res.Count != removed {
			c.t.Errorf("dry run %v: %d removed, want %d", dry, res.Count, removed)
		}
		if bytes[i] = res.Bytes; dry && !slices.Equal(c.files(), before) {
			c.t.Error("a dry run removed something")
		}
	}
	if bytes[0] != bytes[1] {
		c.t.Errorf("the dry run said %d bytes, the cleanup %d", bytes[0], bytes[1])
	}
	return c.files()
}

func (c copies) files() []string {
	c.t.Helper()
	var out []string
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, e := range entries {
		out = append(out, filepath.Join(c.dir, e.Name()))
	}
	return out
}

func pair(paths ...string) []string {
	var out []string
	for _, p := range paths {
		out = append(out, p, sqlbackup.ManifestPath(p))
	}
	slices.Sort(out)
	return out
}

// No manifest stays without its copy, and the size counts both.
func TestBackupCleanupRemovesManifests(t *testing.T) {
	c := newCopies(t)
	c.make(30)
	c.make(20)
	newest := c.make(10)
	var size int64
	for _, p := range c.files() {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		size += fi.Size()
	}
	u, err := storage.Backups(c.st, c.dir, "backups", "Backups", "").Usage(t.Context())
	if err != nil || u.Count != 3 || u.Bytes != size {
		t.Errorf("usage %+v, %v; want 3 of %d bytes", u, err, size)
	}
	if got := c.cleanup(2); !slices.Equal(got, pair(newest)) {
		t.Errorf("left %v", got)
	}
}

func TestBackupCleanupKeepsNewestSoundCopy(t *testing.T) {
	c := newCopies(t)
	c.make(40)
	sound := c.make(30)
	broken, newest := c.make(20), c.make(10)
	c.damage(broken)
	c.damage(newest)
	if got, want := c.cleanup(2), pair(sound, newest); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// Without a sound copy with a manifest, the newest sound one without stays.
func TestBackupCleanupKeepsOldKindCopy(t *testing.T) {
	c := newCopies(t)
	c.bare("starter-20250101T000000Z.db", 40)
	sound := c.bare("starter-20250201T000000Z.db", 30)
	newest := c.make(10)
	c.damage(newest)
	want := append(pair(newest), sound)
	slices.Sort(want)
	if got := c.cleanup(1); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// What is being written stays: a copy in a staging directory, and one whose
// manifest is not there yet.
func TestBackupCleanupLeavesUnfinishedCopies(t *testing.T) {
	c := newCopies(t)
	staging := filepath.Join(c.dir, ".partial-1")
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(staging, "database.db")
	if err := os.WriteFile(inside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.age(inside, 40)
	unfinished := c.bare("starter-20260102T030405.000Z.db", 0)
	newest := c.make(0)
	want := append(pair(newest), staging, unfinished)
	slices.Sort(want)
	if got := c.cleanup(0); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Error(err)
	}
}

// A copy that cannot be read may be the sound one, so nothing goes.
func TestBackupCleanupStopsWhenACopyCannotBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	c := newCopies(t)
	c.make(30)
	c.make(20)
	newest := c.make(10)
	if err := os.Chmod(newest, 0); err != nil {
		t.Fatal(err)
	}
	before := c.files()
	svc := storage.New(c.st, c.dir, []storage.Category{storage.Backups(c.st, c.dir, "backups", "Backups", "")})
	for _, dry := range []bool{true, false} {
		if _, err := svc.Cleanup(store.System(t.Context(), "test"), "backups", 0, dry); err == nil {
			t.Errorf("dry run %v: no error", dry)
		}
	}
	if got := c.files(); !slices.Equal(got, before) {
		t.Errorf("left %v, want %v", got, before)
	}
}
