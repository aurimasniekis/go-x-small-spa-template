// Package settings holds what administrators configure while the server runs:
// sections, each one JSON document with its secrets sealed apart.
//
// A module defines a section with Define and reads it with Get. A secret goes
// in once and never comes out through the API: the document says only that one
// is stored, leaving it out keeps it, and the clear flag removes it.
package settings

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Secret points at the three fields of a section that stand for one secret:
// value (write-only: a new secret), clear (write-only: remove the stored one)
// and has (read-only: one is stored).
type Secret struct {
	Name  string
	Value *string
	Clear *bool
	Has   *bool
}

// Section is a settings section with values of type T.
type Section[T any] struct {
	name, title string
	defaults    func() T
	validate    func(*T, *apperr.Validation)
	secrets     func(*T) []Secret
}

// Define returns the section called name. defaults gives the values of a new
// installation; validate, which may be nil, checks values and may normalize
// them; secrets, which may be nil, lists the secrets among the fields.
func Define[T any](name, title string, defaults func() T, validate func(*T, *apperr.Validation), secrets func(*T) []Secret) *Section[T] {
	return &Section[T]{name: name, title: title, defaults: defaults, validate: validate, secrets: secrets}
}

// Name is the section's name in URLs, and Title its name for people.
func (s *Section[T]) Name() string  { return s.name }
func (s *Section[T]) Title() string { return s.title }

func (s *Section[T]) secretsOf(v *T) []Secret {
	if s.secrets == nil {
		return nil
	}
	return s.secrets(v)
}

// SecretNames lists the section's secrets.
func (s *Section[T]) SecretNames() []string {
	var v T
	names := []string{}
	for _, sec := range s.secretsOf(&v) {
		names = append(names, sec.Name)
	}
	return names
}

// Querier reads: the database or a transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Get reads the section, or its defaults when it was never set, as it may be
// shown: values that have a show method are passed through it.
func (s *Section[T]) Get(ctx context.Context, q Querier) (T, error) {
	v, err := s.AsStored(ctx, q)
	if shown, ok := any(&v).(interface{ show() }); ok {
		shown.show()
	}
	return v, err
}

// AsStored is Get without the show method, for the server's own use.
func (s *Section[T]) AsStored(ctx context.Context, q Querier) (T, error) {
	v := s.defaults()
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE section = ?`, s.name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, fmt.Errorf("settings %s: %w", s.name, err)
	}
	secrets := s.secretsOf(&v)
	if len(secrets) == 0 {
		return v, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT name FROM settings_secrets WHERE section = ?`, s.name)
	stored, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var n string
		err := r.Scan(&n)
		return n, err
	})
	for _, sec := range secrets {
		*sec.Value, *sec.Clear, *sec.Has = "", false, false
		for _, n := range stored {
			*sec.Has = *sec.Has || n == sec.Name
		}
	}
	return v, err
}

// Secret returns a stored secret of the section, or "".
func (s *Section[T]) Secret(ctx context.Context, st *store.Store, name string) (string, error) {
	var sealed []byte
	err := st.Read().QueryRowContext(ctx, `SELECT sealed FROM settings_secrets WHERE section = ? AND name = ?`, s.name, name).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := st.Keys.Open(store.KeySecret, sealContext(s.name, name), sealed)
	return string(plain), err
}

// sealContext binds a sealed secret to its place.
func sealContext(section, name string) []byte { return []byte("settings:" + section + ":" + name) }

// Put replaces the section and returns it as stored. check, which may be nil,
// sees the current value in the same transaction.
func (s *Section[T]) Put(ctx context.Context, st *store.Store, v T, check func(T) error) (T, error) {
	var bad apperr.Validation
	if s.validate != nil {
		s.validate(&v, &bad)
	}
	type write struct {
		name   string
		sealed []byte // nil: remove
	}
	var writes []write
	changed := []string{} // names of secret fields, for the audit log: each try of the transaction starts from them
	for _, sec := range s.secretsOf(&v) {
		bad.Check(*sec.Value == "" || !*sec.Clear, "clear_"+sec.Name, "give a new value or remove the stored one, not both")
		switch {
		case *sec.Value != "":
			sealed, err := st.Keys.Seal(store.KeySecret, sealContext(s.name, sec.Name), []byte(*sec.Value))
			if err != nil {
				return v, err
			}
			writes, changed = append(writes, write{sec.Name, sealed}), append(changed, sec.Name)
		case *sec.Clear:
			writes, changed = append(writes, write{sec.Name, nil}), append(changed, sec.Name)
		}
		// The document never holds them.
		*sec.Value, *sec.Clear, *sec.Has = "", false, false
	}
	if err := bad.Err(); err != nil {
		return v, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	err = st.Tx(ctx, "settings.update", func(tx *sqlitedb.Tx) error {
		names := slices.Clone(changed) // this try's names, so a try that is repeated starts afresh
		cur, err := s.Get(ctx, tx)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		// Compared as stored: what is shown can be less than that.
		stored, err := s.AsStored(ctx, tx)
		if err != nil {
			return err
		}
		before, err := s.values(stored)
		if err != nil {
			return err
		}
		after, err := s.values(v)
		if err != nil {
			return err
		}
		for k, val := range after {
			if !reflect.DeepEqual(before[k], val) {
				names = append(names, k)
			}
		}
		slices.Sort(names)
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (section, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (section) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, s.name, string(raw), tx.NowMillis()); err != nil {
			return err
		}
		for _, w := range writes {
			q, args := `INSERT INTO settings_secrets (section, name, sealed) VALUES (?, ?, ?)
				ON CONFLICT (section, name) DO UPDATE SET sealed = excluded.sealed`, []any{s.name, w.name, w.sealed}
			if w.sealed == nil {
				q, args = `DELETE FROM settings_secrets WHERE section = ? AND name = ?`, []any{s.name, w.name}
			}
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return err
			}
		}
		return st.Record(ctx, tx, store.Change{Kind: "settings", Action: "update", ID: s.name, Name: s.name,
			Details: map[string]any{"changed": names}})
	})
	if err != nil {
		return v, err
	}
	return s.Get(ctx, st.Read())
}

// Stored says whether the section was ever set.
func (s *Section[T]) Stored(ctx context.Context, q Querier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM settings WHERE section = ?`, s.name).Scan(&n)
	return n > 0, err
}

// Reset puts the defaults back and removes the section's secrets.
func (s *Section[T]) Reset(ctx context.Context, st *store.Store) error {
	return st.Tx(ctx, "settings.reset", func(tx *sqlitedb.Tx) error {
		if ok, err := store.Changed(ctx, tx, `DELETE FROM settings WHERE section = ?`, s.name); err != nil || !ok {
			return err
		}
		return st.Record(ctx, tx, store.Change{Kind: "settings", Action: "reset", ID: s.name, Name: s.name})
	})
}

// Raw is a section without its type, for TerraLink, which handles them all
// alike.
type Raw interface {
	Name() string
	Title() string
	SecretNames() []string
	Stored(ctx context.Context, q Querier) (bool, error)
	Reset(ctx context.Context, st *store.Store) error
	// GetValues returns the section as an object without its secret fields.
	GetValues(ctx context.Context, st *store.Store) (map[string]any, error)
	// PutValues stores raw over the defaults. secrets replaces the secrets it
	// names; an empty one is removed.
	PutValues(ctx context.Context, st *store.Store, raw []byte, secrets map[string]string) (map[string]any, error)
}

// ErrSecretInValues is returned by PutValues when raw holds a secret.
var ErrSecretInValues = errors.New("secrets do not belong in the values")

func (s *Section[T]) values(v T) (map[string]any, error) {
	out := map[string]any{}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	for _, n := range s.SecretNames() {
		delete(out, n)
		delete(out, "clear_"+n)
		delete(out, "has_"+n)
	}
	return out, nil
}

// GetValues implements Raw.
func (s *Section[T]) GetValues(ctx context.Context, st *store.Store) (map[string]any, error) {
	v, err := s.Get(ctx, st.Read())
	if err != nil {
		return nil, err
	}
	return s.values(v)
}

// PutValues implements Raw.
func (s *Section[T]) PutValues(ctx context.Context, st *store.Store, raw []byte, secrets map[string]string) (map[string]any, error) {
	v := s.defaults()
	if len(bytes.TrimSpace(raw)) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&v); err != nil {
			return nil, apperr.New(apperr.CodeInvalid, "the values do not fit the section: %s", strings.TrimPrefix(err.Error(), "json: "))
		}
	}
	for _, sec := range s.secretsOf(&v) {
		if *sec.Value != "" || *sec.Clear {
			return nil, ErrSecretInValues
		}
		if n, ok := secrets[sec.Name]; ok {
			*sec.Value, *sec.Clear = n, n == ""
		}
	}
	out, err := s.Put(ctx, st, v, nil)
	if err != nil {
		return nil, err
	}
	return s.values(out)
}
