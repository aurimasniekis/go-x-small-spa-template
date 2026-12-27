package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
// when it started, and writers are not blocked. A copy that does not pass the
// integrity check gets no manifest. It is removed again, as is one that does
// not match its manifest, and then nothing else is deleted. Files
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
	b, err := m.CreateIn(ctx, checked{src}, dir, config.Name, nil)
	if err != nil {
		return "", err
	}
	// What was published is what was checked.
	if err := checkManifest(ctx, b.Path); err != nil {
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

// checked is a source that checks the integrity of its copy. go-x writes the
// manifest after Snapshot, so also a run that is killed leaves no manifest
// next to a copy that was not checked.
type checked struct{ sqlbackup.Source }

// Snapshot implements sqlbackup.Source.
func (c checked) Snapshot(ctx context.Context, dst string) (err error) {
	if err := c.Source.Snapshot(ctx, dst); err != nil {
		return err
	}
	db, err := openCopy(dst)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := integrity(ctx, db); err != nil {
		return fmt.Errorf("the new backup did not pass verification: %w", err)
	}
	return nil
}

// openCopy opens a database file that nothing else writes to. immutable keeps
// SQLite from creating -wal and -shm files next to it.
func openCopy(path string) (*sql.DB, error) { return openURI(path, "mode=ro&immutable=1") }

func integrity(ctx context.Context, db *sql.DB) error {
	var res string
	err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res)
	switch {
	case sqlitedb.IsCorrupt(err):
		return fmt.Errorf("%w: %w", sqlbackup.ErrIntegrity, err)
	case err != nil:
		return fmt.Errorf("check backup: %w", err)
	case res != "ok":
		return fmt.Errorf("%w: %s", sqlbackup.ErrIntegrity, res)
	}
	return nil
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
// manifest passed the integrity check when it was made, so it only has to
// match the manifest still. One without, such as a copy made by an older
// version, has to be a database of this application and pass the integrity
// check. An error means that it could not be told, which is not the same as a
// damaged copy.
func CheckBackup(ctx context.Context, path string) (sound bool, err error) {
	_, err = os.Lstat(sqlbackup.ManifestPath(path))
	switch {
	case err == nil:
		err = checkManifest(ctx, path)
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

// checkManifest compares the copy at path with its manifest. It reads the file
// once, where [sqlbackup.Manager.Verify] also walks every page and index.
func checkManifest(ctx context.Context, path string) (err error) {
	man, err := sqlbackup.ReadManifest(path)
	if err != nil {
		return err
	}
	// A copy that was opened and written to is not what the manifest describes.
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		return sqlbackup.ErrMismatch
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	sum := sha256.New()
	size, err := io.Copy(sum, contextReader{ctx: ctx, r: f})
	if err != nil {
		return err
	}
	if size != man.Size || hex.EncodeToString(sum.Sum(nil)) != man.SHA256 {
		return sqlbackup.ErrMismatch
	}
	return nil
}

// contextReader stops reading a large file when ctx ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// sqliteHeader starts every SQLite database file.
const sqliteHeader = "SQLite format 3\x00"

// checkHeader refuses what SQLite would take for an empty database, such as a
// file of one byte.
func checkHeader(path string) (err error) {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	head := make([]byte, len(sqliteHeader))
	switch _, err := io.ReadFull(f, head); {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return sqlbackup.ErrIntegrity
	case err != nil:
		return err
	}
	if string(head) != sqliteHeader {
		return sqlbackup.ErrIntegrity
	}
	return nil
}

func checkCopy(ctx context.Context, path string) (err error) {
	if err := checkHeader(path); err != nil {
		return err
	}
	db, err := openCopy(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	// Another program's database is sound too, and must not count. Every
	// application from this template has had this table from the start.
	var ours int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'user_recovery_codes'").Scan(&ours); err != nil {
		return fmt.Errorf("check backup: %w", err)
	}
	if ours == 0 {
		return sqlbackup.ErrIntegrity
	}
	return integrity(ctx, db)
}
