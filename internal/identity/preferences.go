package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
)

// MaxPreferences is the largest preferences document, in bytes.
const MaxPreferences = 64 << 10

// Preferences returns the interface preferences of a user: an object that only
// the interface understands, {} when none were saved.
func (s *Users) Preferences(ctx context.Context, userID string) (map[string]any, error) {
	out := map[string]any{}
	var raw string
	err := s.store.db.Read().QueryRowContext(ctx, `SELECT value FROM user_preferences WHERE user_id = ?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal([]byte(raw), &out)
}

// SetPreferences replaces the interface preferences of a user.
func (s *Users) SetPreferences(ctx context.Context, userID string, value map[string]any) error {
	if value == nil {
		value = map[string]any{}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw) > MaxPreferences {
		var v apperr.Validation
		v.Add("value", "must be at most %d bytes of JSON", MaxPreferences)
		return v.Err()
	}
	return s.store.db.Tx(ctx, "user.preferences", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_preferences (user_id, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, userID, string(raw), tx.NowMillis())
		return err
	})
}
