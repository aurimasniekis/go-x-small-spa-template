// Package storage reports what takes up space and cleans it up. A module adds
// a category for the data it keeps.
package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Amount is how much of something there is.
type Amount struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes" doc:"Size of the content; the database also needs room for indexes and free pages"`
}

// Usage is what a category holds.
type Usage struct {
	Amount
	OldestAt time.Time `json:"oldest_at,omitzero"`
}

// Category is one kind of stored data.
type Category struct {
	ID, Label, Description string
	// Usage measures the category.
	Usage func(ctx context.Context) (Usage, error)
	// Due measures what Clean would remove for the same time. Clean removes
	// what is older than before and returns what it removed, also with an error:
	// what it removed until then is recorded. Both are nil for a category that
	// cannot be cleaned.
	Due   func(ctx context.Context, before time.Time) (Amount, error)
	Clean func(ctx context.Context, before time.Time) (Amount, error)
	// files says that Clean writes nothing to the database.
	files bool
}

// CategoryUsage is a category as the API shows it.
type CategoryUsage struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Usage
	Cleanable bool `json:"cleanable"`
}

// Report is everything that takes up space.
type Report struct {
	Database struct {
		SizeBytes int64 `json:"size_bytes"`
		WALBytes  int64 `json:"wal_bytes"`
	} `json:"database"`
	Disk struct {
		TotalBytes uint64 `json:"total_bytes"`
		FreeBytes  uint64 `json:"free_bytes"`
	} `json:"disk"`
	Categories []CategoryUsage `json:"categories"`
	CheckedAt  time.Time       `json:"checked_at"`
}

// CleanupResult is what a cleanup removed, or would remove.
type CleanupResult struct {
	Amount
	DryRun bool `json:"dry_run"`
}

// Service measures and cleans the categories.
type Service struct {
	st         *store.Store
	dir        string
	categories []Category
}

// New returns the service for the database st with its data in dir.
func New(st *store.Store, dir string, categories []Category) *Service {
	return &Service{st: st, dir: dir, categories: categories}
}

// Report measures every category.
func (s *Service) Report(ctx context.Context) (Report, error) {
	r := Report{Categories: []CategoryUsage{}, CheckedAt: time.Now().UTC()}
	r.Database.SizeBytes, r.Database.WALBytes = s.st.Sizes()
	disk, err := health.StatDisk(s.dir)
	if err != nil {
		return r, err
	}
	r.Disk.TotalBytes, r.Disk.FreeBytes = disk.Total, disk.Avail
	for _, c := range s.categories {
		u, err := c.Usage(ctx)
		if err != nil {
			return r, err
		}
		r.Categories = append(r.Categories, CategoryUsage{ID: c.ID, Label: c.Label, Description: c.Description, Usage: u, Cleanable: c.Clean != nil})
	}
	return r, nil
}

// Cleanup removes what a category holds from before the last olderThan days.
// A dry run only counts it.
func (s *Service) Cleanup(ctx context.Context, id string, olderThan int, dryRun bool) (CleanupResult, error) {
	res := CleanupResult{DryRun: dryRun}
	i := slices.IndexFunc(s.categories, func(c Category) bool { return c.ID == id })
	if i < 0 {
		return res, apperr.New(apperr.CodeNotFound, "no such storage category")
	}
	c := s.categories[i]
	if c.Clean == nil {
		return res, apperr.New(apperr.CodeConflict, "%s cannot be cleaned up", c.Label)
	}
	before := time.Now().AddDate(0, 0, -olderThan)
	var err error
	if dryRun {
		res.Amount, err = c.Due(ctx, before)
		return res, err
	}
	// The start is recorded, and committed, before anything goes: without this
	// entry nothing is removed. It stays also when the cleanup fails.
	err = s.st.Tx(ctx, "storage.cleanup", func(tx *sqlitedb.Tx) error {
		return s.st.Record(ctx, tx, store.Change{Kind: "storage", Action: "cleanup_start", ID: c.ID, Name: c.Label,
			Details: map[string]any{"older_than_days": olderThan}})
	})
	if err != nil {
		return res, err
	}
	var failed error // of the cleanup, which may have removed a part by then
	clean := func() { res.Amount, failed = c.Clean(ctx, before) }
	// A category that removes files does so while the caller is confirmed. One
	// that removes rows has a transaction of its own and is asked again there.
	if c.files {
		ran := false
		err = s.st.Tx(ctx, "storage.cleanup", func(*sqlitedb.Tx) error {
			// Once: a second try finds the files gone, and would report that
			// nothing went.
			if !ran {
				ran = true
				clean()
			}
			return nil
		})
		// The transaction writes nothing: once the files are gone, how it ends
		// says nothing about the cleanup, as when the caller hangs up.
		if !ran {
			failed = err
		}
	} else {
		clean()
	}
	// A refusal that stopped it before anything went is in the log already.
	if res.Count == 0 && (errors.Is(failed, store.ErrAccessEnded) || errors.Is(failed, store.ErrNotAllowed)) {
		return res, failed
	}
	// What was removed is gone, so it is recorded also when the caller has hung
	// up or their access has ended, and when a removal failed.
	details := map[string]any{"older_than_days": olderThan, "count": res.Count, "bytes": res.Bytes}
	if failed != nil {
		details["incomplete"] = true
	}
	recorded := s.st.Tx(store.Unconfirmed(context.WithoutCancel(ctx)), "storage.cleanup", func(tx *sqlitedb.Tx) error {
		return s.st.Record(context.WithoutCancel(ctx), tx, store.Change{Kind: "storage", Action: "cleanup", ID: c.ID, Name: c.Label, Details: details, Stopped: failed})
	})
	return res, errors.Join(stoppedAt(failed, res.Count), recorded)
}

// stoppedAt adds to a refusal that stopped a cleanup how much it had removed by
// then: that stays removed, and the answer has to say so.
func stoppedAt(err error, removed int64) error {
	var refused *apperr.Error
	if removed == 0 || !errors.Is(err, store.ErrAccessEnded) && !errors.Is(err, store.ErrNotAllowed) || !errors.As(err, &refused) {
		return err
	}
	return apperr.Wrap(refused.Code, err, "%s. %d entries were removed before that and stay removed", refused.Message, removed)
}

// Table describes rows of a table with a time in Unix milliseconds.
type Table struct {
	Name, Time string
	// Bytes is an SQL expression with the size of a row's content.
	Bytes string
	// Keep is an SQL condition for rows a cleanup leaves alone, or "".
	Keep string
}

// Category returns a category of the table's rows. The names and expressions
// of t become part of the SQL: never take them from a request.
func (t Table) Category(st *store.Store, id, label, description string) Category {
	due := " WHERE " + t.Time + " < ?"
	if t.Keep != "" {
		due += " AND NOT (" + t.Keep + ")"
	}
	amount := `SELECT count(*), coalesce(sum(` + t.Bytes + `), 0) FROM ` + t.Name
	return Category{
		ID: id, Label: label, Description: description,
		Usage: func(ctx context.Context) (Usage, error) {
			var u Usage
			var oldest int64
			err := st.Read().QueryRowContext(ctx, `SELECT count(*), coalesce(sum(`+t.Bytes+`), 0), coalesce(min(`+t.Time+`), 0) FROM `+t.Name).
				Scan(&u.Count, &u.Bytes, &oldest)
			if oldest > 0 {
				u.OldestAt = sqlitedb.FromMillis(oldest)
			}
			return u, err
		},
		Due: func(ctx context.Context, before time.Time) (a Amount, err error) {
			err = st.Read().QueryRowContext(ctx, amount+due, before.UnixMilli()).Scan(&a.Count, &a.Bytes)
			return a, err
		},
		Clean: func(ctx context.Context, before time.Time) (a Amount, err error) {
			// Counted in the same transaction, so the answer is what went.
			err = st.Tx(ctx, "storage.cleanup", func(tx *sqlitedb.Tx) error {
				if err := tx.QueryRowContext(ctx, amount+due, before.UnixMilli()).Scan(&a.Count, &a.Bytes); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `DELETE FROM `+t.Name+due, before.UnixMilli())
				return err
			})
			if err != nil {
				a = Amount{} // rolled back: nothing went
			}
			return a, err
		},
	}
}

// Files returns a category of the files below dir whose names end in suffix.
// A cleanup always leaves the newest one.
func Files(dir, suffix, id, label, description string) Category {
	type file struct {
		path string
		size int64
		at   time.Time
	}
	list := func() ([]file, error) {
		var out []file
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(path, suffix) {
				return err
			}
			info, err := d.Info()
			if err == nil {
				out = append(out, file{path, info.Size(), info.ModTime()})
			}
			return err
		})
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		slices.SortFunc(out, func(a, b file) int { return a.at.Compare(b.at) })
		return out, err
	}
	clean := func(before time.Time, remove bool) (Amount, error) {
		var a Amount
		files, err := list()
		if err != nil || len(files) == 0 {
			return a, err
		}
		for _, f := range files[:len(files)-1] {
			if !f.at.Before(before) {
				break
			}
			if remove {
				if err := os.Remove(f.path); err != nil {
					return a, err
				}
			}
			a.Count++
			a.Bytes += f.size
		}
		return a, nil
	}
	return Category{
		ID: id, Label: label, Description: description, files: true,
		Usage: func(context.Context) (Usage, error) {
			var u Usage
			files, err := list()
			for _, f := range files {
				u.Count++
				u.Bytes += f.size
			}
			if len(files) > 0 {
				u.OldestAt = files[0].at.UTC()
			}
			return u, err
		},
		Due:   func(_ context.Context, before time.Time) (Amount, error) { return clean(before, false) },
		Clean: func(_ context.Context, before time.Time) (Amount, error) { return clean(before, true) },
	}
}
