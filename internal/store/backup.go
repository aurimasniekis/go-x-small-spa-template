package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/sqlbackup"
	"github.com/aurimasniekis/go-x/sqlitedb"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// Backup writes a consistent copy of the database at dbPath into dir, with a
// manifest next to it, and then deletes all but the newest keep such copies.
// It returns the path of the new copy.
//
// The database is opened read-only and without the single-writer lock, so it
// is safe beside a running server: the copy holds every transaction committed
// when it started, and writers are not blocked. A copy that does not pass
// verification is removed again, and then nothing else is deleted. Files
// without a manifest, such as copies made by older versions, stay.
func Backup(ctx context.Context, dbPath, dir string, keep int, now time.Time, log *slog.Logger) (string, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return "", fmt.Errorf("database: %w", err)
	}
	return backupFrom(ctx, readOnly(dbPath), dir, keep, now, log)
}

// readOnly is the database at its path as a source of copies. sqlitedb.Open
// would open it for writing, beside the server.
type readOnly string

// Snapshot implements sqlbackup.Source.
func (path readOnly) Snapshot(ctx context.Context, dst string) error {
	return vacuumInto(ctx, string(path), dst)
}

func backupFrom(ctx context.Context, src sqlbackup.Source, dir string, keep int, now time.Time, log *slog.Logger) (string, error) {
	// go-x reads 0 as no limit.
	if keep < 1 {
		return "", fmt.Errorf("keep must be at least 1, got %d", keep)
	}
	m, err := sqlbackup.New(sqlbackup.WithClock(func() time.Time { return now }), sqlbackup.WithLogger(log))
	if err != nil {
		return "", err
	}
	b, err := m.CreateIn(ctx, src, dir, config.Name, nil)
	if err != nil {
		return "", err
	}
	if _, err := m.Verify(ctx, b.Path); err != nil {
		// The manifest goes first: without it the copy is not taken for a
		// finished backup.
		return "", errors.Join(fmt.Errorf("the new backup did not pass verification and was removed: %w", err),
			removeIfThere(sqlbackup.ManifestPath(b.Path)), removeIfThere(b.Path))
	}
	// After the clock went back, older copies carry later times, and pruning
	// by time would delete the copy just made.
	all, err := m.List(ctx, filepath.Dir(b.Path))
	if err != nil {
		return b.Path, err
	}
	later := 0
	for _, other := range all {
		if other.Path != b.Path && strings.HasPrefix(filepath.Base(other.Path), config.Name+"-") &&
			other.Manifest.CreatedAt >= b.Manifest.CreatedAt {
			later++
		}
	}
	if later >= keep {
		log.Warn("old backups were not deleted: others are dated later than the new one; check the clock",
			"file", b.Path, "later", later)
		return b.Path, nil
	}
	_, err = m.Prune(ctx, filepath.Dir(b.Path), sqlbackup.Retention{Prefix: config.Name, KeepLast: keep})
	return b.Path, err
}

func removeIfThere(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// openURI opens the database file at path with the options of query.
func openURI(path, query string) (*sql.DB, error) {
	// A relative path in a URI is read as a host name.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: query}
	return sql.Open("sqlite", u.String())
}

func vacuumInto(ctx context.Context, src, dst string) (err error) {
	db, err := openURI(src, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(30000)"}}.Encode())
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("copy database: %w", err)
	}
	return os.Chmod(dst, 0o600)
}

// CheckBackup reports whether the copy at path is sound. A copy with a
// manifest is verified against it; one without, such as a copy made by an
// older version, has to pass SQLite's integrity check. An error means that it
// could not be told, which is not the same as a damaged copy.
func CheckBackup(ctx context.Context, path string) (sound bool, err error) {
	_, err = os.Lstat(sqlbackup.ManifestPath(path))
	switch {
	case err == nil:
		var m *sqlbackup.Manager
		if m, err = sqlbackup.New(); err == nil {
			_, err = m.Verify(ctx, path)
		}
	case errors.Is(err, fs.ErrNotExist):
		err = checkCopy(ctx, path)
	}
	var unreadable *fs.PathError
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist): // removed meanwhile
		return false, nil
	// A file that cannot be read says nothing about what is in it.
	case errors.As(err, &unreadable):
		return false, err
	case errors.Is(err, sqlbackup.ErrManifest), errors.Is(err, sqlbackup.ErrMismatch),
		errors.Is(err, sqlbackup.ErrIntegrity), sqlitedb.IsCorrupt(err):
		return false, nil
	}
	return false, err
}

func checkCopy(ctx context.Context, path string) (err error) {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	// SQLite takes an empty file for an empty database.
	if fi.Size() == 0 {
		return sqlbackup.ErrIntegrity
	}
	db, err := openURI(path, "mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res); err != nil {
		return fmt.Errorf("check backup: %w", err)
	}
	if res != "ok" {
		return fmt.Errorf("%w: %s", sqlbackup.ErrIntegrity, res)
	}
	return nil
}
