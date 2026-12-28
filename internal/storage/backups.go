package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlbackup"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// unfinishedFor is how long a copy that is named like a new one and has no
// manifest is left alone: the manifest is written last, so it may be on its way.
const unfinishedFor = 24 * time.Hour

// newName is how go-x names a copy.
var newName = regexp.MustCompile(`-\d{8}T\d{6}\.\d{3}Z(-\d+)?\.db$`)

type backup struct {
	path     string
	manifest bool
	// size is of the copy and its manifest.
	size int64
	// at is when the manifest says it was made, else when it was written.
	at, written time.Time
}

// backups lists the copies below dir, oldest first. A backup still being
// written is in a directory whose name starts with a dot, and is not listed.
func backups(dir string) ([]backup, error) {
	var out []backup
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist): // gone while looking
			return nil
		case err != nil:
			return err
		case d.IsDir() && path != dir && strings.HasPrefix(d.Name(), "."):
			return fs.SkipDir
		case !d.Type().IsRegular() || !strings.HasSuffix(path, ".db"):
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		b := backup{path: path, size: info.Size(), at: info.ModTime(), written: info.ModTime()}
		m, err := os.Lstat(sqlbackup.ManifestPath(path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		default:
			b.manifest = true
			b.size += m.Size()
			if man, err := sqlbackup.ReadManifest(path); err == nil && man.CreatedAt > 0 {
				b.at = time.UnixMilli(man.CreatedAt)
			}
		}
		out = append(out, b)
		return nil
	})
	slices.SortStableFunc(out, func(a, b backup) int { return a.at.Compare(b.at) })
	return out, err
}

// stopped is the answer when a file stopped a request. It says why, as far as
// the system told, without the server's paths.
func stopped(err error, format string, args ...any) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	msg := fmt.Sprintf(format, args...)
	var file *fs.PathError
	if errors.As(err, &file) {
		msg += " (" + file.Err.Error() + ")"
	}
	return apperr.Wrap(apperr.CodeInternal, err, "%s", msg)
}

// removable are the backups from before the time that may go. The newest one
// stays, and so does the newest that passes its check: of those with a
// manifest, or, when none of them does, of those without.
func removable(ctx context.Context, dir string, before time.Time) ([]backup, error) {
	all, err := backups(dir)
	if err != nil {
		return nil, stopped(err, "Nothing was removed: the folder of the backups could not be read")
	}
	if len(all) == 0 {
		return nil, nil
	}
	var old []backup
	for _, b := range all[:len(all)-1] {
		unfinished := !b.manifest && newName.MatchString(b.path) && time.Since(b.written) < unfinishedFor
		if b.at.Before(before) && !unfinished {
			old = append(old, b)
		}
	}
	if len(old) == 0 {
		return nil, nil
	}
	for _, manifest := range []bool{true, false} {
		for _, b := range slices.Backward(all) {
			if b.manifest != manifest {
				continue
			}
			sound, err := store.CheckBackup(ctx, b.path)
			if err != nil {
				// Without knowing which copy is sound, none may go.
				return nil, stopped(err, "Nothing was removed: the backup %s could not be checked", filepath.Base(b.path))
			}
			if sound {
				return slices.DeleteFunc(old, func(o backup) bool { return o.path == b.path }), nil
			}
		}
	}
	return old, nil
}

// remove deletes the copies with their manifests.
func remove(list []backup) (a Amount, err error) {
	failed := func(err error, b backup) error {
		done := "Nothing was removed: the"
		if a.Count > 0 {
			done = fmt.Sprintf("Backups removed: %d. Then the", a.Count)
		}
		return stopped(err, "%s backup %s could not be removed", done, filepath.Base(b.path))
	}
	for _, b := range list {
		// The manifest goes first, so that a failure leaves a copy, which is
		// still listed, and never a manifest alone.
		if b.manifest {
			if err := os.Remove(sqlbackup.ManifestPath(b.path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return a, failed(err, b)
			}
		}
		if err := os.Remove(b.path); errors.Is(err, fs.ErrNotExist) {
			continue // the backup command pruned it meanwhile
		} else if err != nil {
			return a, failed(err, b)
		}
		a.Count++
		a.Bytes += b.size
	}
	return a, nil
}

// Backups returns a category of the database copies below dir, each with its
// manifest. A cleanup never removes the newest copy, nor the newest one that
// passes its check.
func Backups(st *store.Store, dir, id, label, description string) Category {
	return Category{
		ID: id, Label: label, Description: description,
		Usage: func(context.Context) (Usage, error) {
			var u Usage
			all, err := backups(dir)
			if err != nil {
				return u, stopped(err, "The folder of the backups could not be read")
			}
			for _, b := range all {
				u.Count++
				u.Bytes += b.size
			}
			if len(all) > 0 {
				u.OldestAt = all[0].at.UTC()
			}
			return u, nil
		},
		Due: func(ctx context.Context, before time.Time) (a Amount, err error) {
			list, err := removable(ctx, dir, before)
			for _, b := range list {
				a.Count++
				a.Bytes += b.size
			}
			return a, err
		},
		Clean: func(ctx context.Context, before time.Time) (a Amount, err error) {
			// Verifying reads whole copies, so it happens before the
			// transaction, which holds up every save.
			list, err := removable(ctx, dir, before)
			if err != nil || len(list) == 0 {
				return a, err
			}
			// The caller is confirmed while the files go.
			ran := false
			var failed error
			err = st.Tx(ctx, "storage.cleanup", func(*sqlitedb.Tx) error {
				// Once: a second try finds the files gone, and would report
				// that nothing went.
				if !ran {
					ran = true
					a, failed = remove(list)
				}
				return nil
			})
			if !ran {
				return a, err
			}
			return a, failed
		},
	}
}
