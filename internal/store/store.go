// Package store opens the SQLite database: schema, encryption keys, audit
// log, change feed and the outbox of published events.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/changefeed"
	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/pubsub"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlkeystore"
	"github.com/aurimasniekis/go-x/sqlmigrate"

	"github.com/aurimasniekis/go-x-small-spa-template/migrations"
)

// snapshotsKept is how many copies from before a migration are kept, for each
// migration set.
const snapshotsKept = 3

// Key purposes. Each has its own key, so one never opens what another sealed.
const (
	KeySession  keyring.Purpose = "session"
	KeyAPIToken keyring.Purpose = "api-token"
	// KeyRecovery digests recovery codes. Rotating it invalidates them all.
	KeyRecovery keyring.Purpose = "recovery"
	KeyTOTP     keyring.Purpose = "totp"
	KeyAudit    keyring.Purpose = "audit"
	// KeySecret seals settings secrets, webhook secrets and the like.
	KeySecret keyring.Purpose = "secret"
)

// Store is the database with everything a service needs to change it.
type Store struct {
	*sqlitedb.DB
	Keys  *keyring.Keyring
	Audit *audit.Recorder
	Chain *auditchain.Store
	// Changes wakes the readers of the change feed after a commit.
	Changes  *pubsub.Bus[changefeed.Change]
	recorder *changefeed.Recorder
	recorded []func(context.Context, *sqlitedb.Tx, Change) error
}

// Open opens the database at path, creating it and its directory, and brings
// the schema up to date: the template's and the application's migrations, then
// those in extra. It refuses a database another process has open and a key
// that did not create the stored keys. events are the names of all events, see
// migrations.Sets.
func Open(ctx context.Context, path string, kek keyring.KeyWrapper, log *slog.Logger, events []string, extra ...migrations.Set) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	db, err := sqlitedb.Open(ctx, path, sqlitedb.WithLock(), sqlitedb.WithSynchronous(sqlitedb.SynchronousFull))
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	s, err := New(ctx, db, kek, log, events, extra...)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

// New prepares an open database, as Open does.
func New(ctx context.Context, db *sqlitedb.DB, kek keyring.KeyWrapper, log *slog.Logger, events []string, extra ...migrations.Set) (*Store, error) {
	if err := migrate(ctx, db, log, append(migrations.Sets(events, log), extra...)); err != nil {
		return nil, err
	}
	keys, err := keyring.Load(ctx, sqlkeystore.New(db), kek,
		[]keyring.Purpose{KeySession, KeyAPIToken, KeyRecovery, KeyTOTP, KeyAudit, KeySecret})
	if err != nil {
		return nil, fmt.Errorf("load encryption keys: %w", err)
	}
	chain, err := auditchain.New(ctx, db, auditchain.WithSealer(keys.Sealer(KeyAudit)))
	if err != nil {
		return nil, fmt.Errorf("open audit log: %w", err)
	}
	bus := pubsub.New[changefeed.Change]()
	return &Store{
		DB: db, Keys: keys, Chain: chain, Audit: audit.New(chain, audit.WithLogger(log)),
		Changes: bus, recorder: changefeed.NewRecorder(bus),
	}, nil
}

// AccountTables names the account tables. They have the names they always had,
// because an application's tables refer to them.
func AccountTables() sqlusers.Option {
	return sqlusers.WithTables(sqlusers.Tables{
		Users: "users", UserRoles: "user_roles", Identities: "user_identities", RecoveryCodes: "user_recovery_codes",
	})
}

// migrate runs the core set, installs the tables of go-x and runs the other
// sets. A module refuses a table of an earlier form, which the core set
// changes, and an application's tables may refer to those of a module.
func migrate(ctx context.Context, db *sqlitedb.DB, log *slog.Logger, sets []migrations.Set) error {
	if err := apply(ctx, db, log, sets[0]); err != nil {
		return err
	}
	if err := install(ctx, db); err != nil {
		return err
	}
	for _, set := range sets[1:] {
		if err := apply(ctx, db, log, set); err != nil {
			return err
		}
	}
	return nil
}

func install(ctx context.Context, db *sqlitedb.DB) error {
	for _, in := range []struct {
		what    string
		install func() error
	}{
		{"auth", func() error { return sqlstore.Install(ctx, db) }},
		{"account", func() error { return sqlusers.Install(ctx, db, AccountTables()) }},
		{"key", func() error { return sqlkeystore.Install(ctx, db) }},
		{"change feed", func() error { return changefeed.Install(ctx, db.Write()) }},
		{"outbox", func() error { return outbox.Install(ctx, db.Write()) }},
	} {
		if err := in.install(); err != nil {
			return fmt.Errorf("install %s tables: %w", in.what, err)
		}
	}
	return nil
}

func apply(ctx context.Context, db *sqlitedb.DB, log *slog.Logger, set migrations.Set) error {
	migs, err := sqlmigrate.Load(set.Files)
	if err != nil {
		return fmt.Errorf("load migrations of %s: %w", set.Table, err)
	}
	migs = append(migs, set.Go...)
	if len(migs) == 0 {
		return nil
	}
	m, err := sqlmigrate.New(migs, sqlmigrate.WithLogger(log), sqlmigrate.WithTable(set.Table),
		sqlmigrate.WithSnapshots(filepath.Join(SnapshotDir(db.Path()), set.Table), snapshotsKept, db.Snapshot))
	if err != nil {
		return fmt.Errorf("prepare migrations of %s: %w", set.Table, err)
	}
	if set.Check != nil {
		if err := set.Check(ctx, db.Write()); err != nil {
			return fmt.Errorf("migrate database (%s): %w", set.Table, err)
		}
	}
	if _, err := m.Up(ctx, db.Write()); err != nil {
		return fmt.Errorf("migrate database (%s): %w", set.Table, err)
	}
	return nil
}

// SnapshotDir is where copies of the database at dbPath from before a
// migration are kept, one directory for each migration set.
func SnapshotDir(dbPath string) string { return filepath.Join(filepath.Dir(dbPath), "snapshots") }

// Change describes one committed modification of a resource.
type Change struct {
	// Kind is the resource type, such as "user"; Action is "create",
	// "update", "delete" or a verb of the resource.
	Kind, Action string
	ID, Name     string
	Version      int64
	// Details go to the audit log. Never put secrets here.
	Details map[string]any
	// Event is what a published event says about the change; nil: the
	// resource's ID and name.
	Event any
	// Stopped is the error that ended the change after it was begun: the audit
	// log has it as denied when it refused the caller, else as a failure. The
	// error's text is not stored.
	Stopped error
}

// EventName is the name a change is published under, such as user.created.
func (c Change) EventName() string {
	switch c.Action {
	case "create":
		return c.Kind + ".created"
	case "update":
		return c.Kind + ".updated"
	case "delete":
		return c.Kind + ".deleted"
	}
	return c.Kind + "." + c.Action
}

// OnRecord adds a function that Record calls in the transaction of every
// recorded change. Add them before the store is used.
func (s *Store) OnRecord(f func(context.Context, *sqlitedb.Tx, Change) error) {
	s.recorded = append(s.recorded, f)
}

// Record writes the audit event of a change, publishes it to whoever listens
// with OnRecord and tells watching browsers about it, all only if tx commits.
func (s *Store) Record(ctx context.Context, tx *sqlitedb.Tx, c Change) error {
	event := audit.Event{
		Action: c.Kind + "." + c.Action, Target: audit.Target{Kind: c.Kind, ID: c.ID, Name: c.Name}, Details: c.Details,
	}
	if reason := refusal(c.Stopped); reason != "" {
		event.Outcome, event.Reason = audit.OutcomeDenied, reason
	} else if c.Stopped != nil {
		event.Outcome = audit.OutcomeFailure
	}
	if err := s.Audit.RecordTx(ctx, tx, event); err != nil {
		return err
	}
	for _, f := range s.recorded {
		if err := f(ctx, tx, c); err != nil {
			return err
		}
	}
	return s.Notify(ctx, tx, c)
}

// Notify only tells watching browsers, for what the server does by itself.
func (s *Store) Notify(ctx context.Context, tx *sqlitedb.Tx, c Change) error {
	action := changefeed.Updated
	switch c.Action {
	case "create":
		action = changefeed.Created
	case "delete":
		action = changefeed.Deleted
	}
	_, err := s.recorder.Record(ctx, tx, changefeed.Change{Type: c.Kind, ID: c.ID, Action: action, Version: c.Version})
	return err
}

// WithActor makes a the one who is recorded for changes.
func WithActor(ctx context.Context, a audit.Actor) context.Context { return audit.WithActor(ctx, a) }

// System returns ctx for work of a part of the server itself, which is the
// actor of what it records. Tx writes for it without a caller to confirm.
func System(ctx context.Context, name string) context.Context {
	ctx = context.WithValue(ctx, systemKey{}, true)
	return WithActor(ctx, audit.Actor{Kind: "system", ID: name, Name: name})
}

// Changed runs a conditional write and reports whether it changed exactly one
// row, which is how every compare-and-swap is done.
func Changed(ctx context.Context, tx *sqlitedb.Tx, query string, args ...any) (bool, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Collect reads every row with scan.
func Collect[T any](rows *sql.Rows, err error, scan func(*sql.Rows) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
