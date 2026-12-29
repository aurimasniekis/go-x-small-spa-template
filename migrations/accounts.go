package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/sqlmigrate"
)

// accountsVersion is the version of moveAccounts in the core set.
const accountsVersion = 5

// accountColumns are the columns of the account tables before the move.
//
//nolint:gochecknoglobals // constant list
var accountColumns = []struct {
	table   string
	columns []string
}{
	{"users", []string{
		"id", "username", "display_name", "password_hash", "totp_secret", "totp_enabled", "totp_last_step",
		"disabled", "created_at", "updated_at",
	}},
	{"user_roles", []string{"user_id", "role"}},
	{"user_identities", []string{"issuer", "subject", "user_id", "created_at"}},
	{"user_recovery_codes", []string{"id", "user_id", "digest", "used_at"}},
}

// The index that the move adds to a table of API tokens without public IDs.
const publicIDIndex = "auth_api_tokens_public_id"

// accountNames are the tables and indexes that the move and the installation of
// go-x auth/sqlusers after it add. That one leaves an index out when its name is
// taken, and fails for a table when there is no way back any more.
//
//nolint:gochecknoglobals // constant list
var accountNames = []string{
	"auth_groups", "auth_group_roles", "auth_group_roles_role", "auth_group_members", "auth_group_members_user",
	"user_roles_role", "user_recovery_codes_new",
}

// These find a name of its own, not one that contains it.
var (
	recoveryCodesUse = regexp.MustCompile(`(?i)\buser_recovery_codes\b`)
	usersUse         = regexp.MustCompile(`(?i)\busers\b`)
	disabledUse      = regexp.MustCompile(`(?i)\bdisabled\b`)
	disabledQuoted   = regexp.MustCompile(`(?i)"disabled"`)
)

// disabledAdvice has to be true for an object that is refused only because of
// the words in it, too.
const disabledAdvice = "remove it before the upgrade and add it again after it, with disabled_at where it means the account " +
	"(0 is an enabled account)"

const (
	addPublicID = `
ALTER TABLE auth_api_tokens ADD COLUMN public_id TEXT;
CREATE UNIQUE INDEX ` + publicIDIndex + ` ON auth_api_tokens (public_id);`

	// The SQL is that of go-x auth/sqlusers v0.5.0, copied: a later version of
	// it must not change what this migration does. Zero-padded, the new IDs of
	// the recovery codes sort as the old ones did.
	growAccounts = `
ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN email_verified_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN disabled_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
UPDATE users SET disabled_at = max(1, updated_at) WHERE disabled <> 0;
CREATE INDEX user_roles_role ON user_roles (role, user_id);
CREATE TABLE user_recovery_codes_new (
    id      TEXT    NOT NULL PRIMARY KEY,
    user_id TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    digest  BLOB    NOT NULL,
    used_at INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT INTO user_recovery_codes_new (id, user_id, digest, used_at)
SELECT printf('urc_%020d', id), user_id, digest, used_at FROM user_recovery_codes;`

	// How many accounts are not disabled exactly as before, and how many
	// recovery codes are not what they were.
	accountsDiffer = `SELECT (SELECT count(*) FROM users WHERE (disabled <> 0) <> (disabled_at <> 0)),
	(SELECT count(*) FROM user_recovery_codes o LEFT JOIN user_recovery_codes_new n ON n.id = printf('urc_%020d', o.id)
		AND n.user_id = o.user_id AND n.digest = o.digest AND n.used_at = o.used_at WHERE n.id IS NULL)
	+ abs((SELECT count(*) FROM user_recovery_codes) - (SELECT count(*) FROM user_recovery_codes_new))`

	replaceRecoveryCodes = `
DROP TABLE user_recovery_codes;
ALTER TABLE user_recovery_codes_new RENAME TO user_recovery_codes;
CREATE INDEX user_recovery_codes_user ON user_recovery_codes (user_id);`

	usableAdministrators = `SELECT count(*) FROM users u JOIN user_roles r ON r.user_id = u.id AND r.role = 'admin'
	WHERE u.disabled_at = 0 AND (u.password_hash <> '' OR EXISTS (SELECT 1 FROM user_identities WHERE user_id = u.id))`
)

// moveAccounts gives the account tables the form of go-x auth/sqlusers. They
// keep their names and their rows, because an application's tables refer to
// them. What it cannot move without a guess stops it, and says what to do.
//
// Everything happens in the migration's transaction: after an error, or when
// the server is killed, the database is as it was and the next start begins
// again. It is one migration, not two, so that every copy a failed start makes
// is one that the version before can open.
func moveAccounts(log *slog.Logger) sqlmigrate.Migration {
	return sqlmigrate.Migration{Version: accountsVersion, Name: "accounts_go_x", Func: func(ctx context.Context, tx *sql.Tx) error {
		m := accountMove{tx: tx, log: log}
		return m.run(ctx)
	}}
}

// checkAccounts tries the move without keeping it, when older migrations have to
// run first. These cannot be undone, so what stops the move has to stop them
// too: the version that wrote the database can then still open it.
func checkAccounts(ctx context.Context, db *sql.DB) (err error) {
	var known int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&known); err != nil || known == 0 {
		return err
	}
	var version int
	if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return err
	}
	if version == 0 || version >= accountsVersion-1 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tx.Rollback()) }()
	m := accountMove{tx: tx, log: slog.New(slog.DiscardHandler)}
	return m.run(ctx)
}

type accountMove struct {
	tx  *sql.Tx
	log *slog.Logger
}

func (m *accountMove) run(ctx context.Context) error {
	start := time.Now()
	for _, check := range []func(context.Context) error{m.checkColumns, m.checkNames, m.checkRows} {
		if err := check(ctx); err != nil {
			return fmt.Errorf("the accounts were not changed: %w", err)
		}
	}
	if err := m.addTokenPublicID(ctx); err != nil {
		return err
	}
	if err := m.exec(ctx, "add the new columns", growAccounts); err != nil {
		return err
	}
	var accounts, codes int
	if err := m.tx.QueryRowContext(ctx, accountsDiffer).Scan(&accounts, &codes); err != nil {
		return fmt.Errorf("compare the accounts: %w", err)
	}
	if accounts != 0 || codes != 0 {
		return fmt.Errorf("the accounts were not changed: %d accounts and %d recovery codes would not be what they were", accounts, codes)
	}
	total, err := m.count(ctx, `SELECT count(*) FROM users`)
	if err != nil {
		return err
	}
	usable, err := m.count(ctx, usableAdministrators)
	if err != nil {
		return err
	}
	if total > 0 && usable == 0 {
		m.log.WarnContext(ctx, "accounts: no enabled administrator has a password or a linked identity; add one with create-admin")
	}
	if err := m.exec(ctx, "replace the recovery codes", replaceRecoveryCodes); err != nil {
		return err
	}
	if err := m.exec(ctx, "remove the old column", `ALTER TABLE users DROP COLUMN disabled`); err != nil {
		if strings.Contains(err.Error(), "after drop column") {
			return fmt.Errorf(`the accounts were not changed: a view, trigger or index of your own names the accounts and "disabled"; %s: %w`,
				disabledAdvice, err)
		}
		return err
	}
	if total > 0 {
		m.log.InfoContext(ctx, "accounts: moved to the tables of go-x", "accounts", total, "duration", time.Since(start).String())
	}
	return nil
}

// checkColumns refuses a column that is not the template's: go-x accepts only
// its own, and the application's code would fail without it.
func (m *accountMove) checkColumns(ctx context.Context) error {
	for _, t := range accountColumns {
		// table_xinfo also has generated columns.
		have, err := m.texts(ctx, `SELECT name FROM pragma_table_xinfo(?) ORDER BY cid`, t.table)
		if err != nil {
			return err
		}
		for _, c := range have {
			if !slices.Contains(t.columns, c) {
				return fmt.Errorf("%s.%s is a column of your own in a table of the accounts; move it to a table of your own first", t.table, c)
			}
		}
	}
	return nil
}

func (m *accountMove) checkNames(ctx context.Context) error {
	names, err := m.texts(ctx, `SELECT lower(name) FROM sqlite_master ORDER BY name`)
	if err != nil {
		return err
	}
	taken := accountNames
	tokens, err := m.tokenColumns(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(tokens, "public_id") {
		taken = append(slices.Clone(taken), publicIDIndex)
	}
	for _, n := range taken {
		if slices.Contains(names, n) {
			return fmt.Errorf("the name %s is taken, and go-x needs it for the accounts; rename what has it first", n)
		}
	}
	return m.checkUses(ctx)
}

// checkUses refuses what the application made of the old form: building the
// recovery codes again would drop or break it. SQLite itself refuses to drop a
// column that is in use, but for two cases: a trigger that sets it, which would
// fail later, and a name in double quotes, which SQLite takes for a text when
// there is no such column. A disabled account could then count as an enabled one.
func (m *accountMove) checkUses(ctx context.Context) error {
	rows, err := m.tx.QueryContext(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_master WHERE sql IS NOT NULL
		AND name NOT IN ('user_recovery_codes', 'user_recovery_codes_user') ORDER BY name`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, name, table, text string
		if err := rows.Scan(&kind, &name, &table, &text); err != nil {
			return err
		}
		if recoveryCodesUse.MatchString(text) {
			return fmt.Errorf("the %s %s uses the table user_recovery_codes, which is built again; remove it first", kind, name)
		}
		accounts := usersUse.MatchString(text) && disabledUse.MatchString(text)
		var uses bool
		switch kind {
		case "trigger":
			// Through a view it reaches the column without naming users.
			uses = accounts || disabledQuoted.MatchString(text)
		case "view":
			uses = disabledQuoted.MatchString(text)
		case "index":
			uses = strings.EqualFold(table, "users") && disabledUse.MatchString(text)
		}
		if uses {
			words := `"disabled" in double quotes`
			if accounts {
				words = `the accounts and "disabled"`
			}
			return fmt.Errorf("the %s %s names %s; %s", kind, name, words, disabledAdvice)
		}
	}
	return rows.Err()
}

func (m *accountMove) checkRows(ctx context.Context) error {
	// Only a tool that does not enforce foreign keys can leave these.
	for _, table := range []string{"user_roles", "user_identities", "user_recovery_codes"} {
		ids, err := m.texts(ctx, `SELECT user_id FROM `+table+` WHERE user_id NOT IN (SELECT id FROM users) ORDER BY user_id LIMIT 1`)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			return fmt.Errorf("%s has a row of the account %q, which does not exist; delete the row first", table, ids[0])
		}
	}
	ids, err := m.texts(ctx, `SELECT user_id FROM user_roles WHERE role = '' ORDER BY user_id LIMIT 1`)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		return fmt.Errorf("the account %q has an empty role; delete that row of user_roles first", ids[0])
	}
	return nil
}

// addTokenPublicID adds what go-x auth/sqlstore expects of a table of API tokens
// that is there already. A new database gets the table after the migrations.
func (m *accountMove) addTokenPublicID(ctx context.Context) error {
	columns, err := m.tokenColumns(ctx)
	if err != nil {
		return err
	}
	if len(columns) == 0 || slices.Contains(columns, "public_id") {
		return nil
	}
	return m.exec(ctx, "add the public ID of API tokens", addPublicID)
}

// tokenColumns returns the columns of the table of API tokens, none when there
// is no table yet.
func (m *accountMove) tokenColumns(ctx context.Context) ([]string, error) {
	return m.texts(ctx, `SELECT name FROM pragma_table_info('auth_api_tokens')`)
}

func (m *accountMove) exec(ctx context.Context, what, query string) error {
	if _, err := m.tx.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (m *accountMove) count(ctx context.Context, query string) (n int, err error) {
	if err := m.tx.QueryRowContext(ctx, query).Scan(&n); err != nil {
		return 0, fmt.Errorf("count the accounts: %w", err)
	}
	return n, nil
}

// texts returns the one column that a query selects.
func (m *accountMove) texts(ctx context.Context, query string, args ...any) (out []string, err error) {
	rows, err := m.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
