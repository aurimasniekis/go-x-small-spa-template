package app_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/sqlusers"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

func moveAccounts(t *testing.T, file string) error {
	t.Helper()
	return migrateWith(t.Context(), accountsKey, file, slog.New(slog.DiscardHandler))
}

// fileTexts returns the one column that a query selects from a file.
func fileTexts(t *testing.T, file, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	return texts(t, db, query)
}

// The move gives the tables the form of go-x and keeps every row, and the next
// start has nothing left to do.
func TestMoveOfAccounts(t *testing.T) {
	file := accountsFile(t)
	const (
		codes = `SELECT concat_ws(' ', user_id, hex(digest), used_at) FROM user_recovery_codes ORDER BY id`
		same  = `SELECT concat_ws(' ', id, username, display_name, password_hash, hex(totp_secret), totp_enabled, totp_last_step, created_at, updated_at, %s) FROM users ORDER BY id`
	)
	before, codesBefore := contents(t, file), fileTexts(t, file, codes)
	users := fileTexts(t, file, fmt.Sprintf(same, "iif(disabled, updated_at, 0)"))
	if err := moveAccounts(t, file); err != nil {
		t.Fatal(err)
	}
	after := contents(t, file)
	if got := fileTexts(t, file, codes); len(got) == 0 || !slices.Equal(got, codesBefore) {
		t.Errorf("recovery codes %q, want %q", got, codesBefore)
	}
	if got := fileTexts(t, file, fmt.Sprintf(same, "disabled_at")); !slices.Equal(got, users) {
		t.Errorf("accounts %q, want %q", got, users)
	}
	// The other tables are not part of the move, but for the new column.
	for _, table := range []string{"user_roles", "user_identities", "user_preferences", "auth_sessions", "webhooks", "webhook_endpoints", "garden_notes", "audit_events"} {
		if after[table] != before[table] || after[table] == "" {
			t.Errorf("%s is not what it was", table)
		}
	}
	if broken := fileTexts(t, file, `SELECT "table" FROM pragma_foreign_key_check`); len(broken) != 0 {
		t.Errorf("rows without what they refer to: %q", broken)
	}

	if err := moveAccounts(t, file); err != nil {
		t.Fatal(err)
	}
	sameContents(t, "after a second start", contents(t, file), after)

	s, _ := serveAccounts(t, file)
	if err := sqlusers.Verify(t.Context(), s.Store.DB, store.AccountTables()); err != nil {
		t.Error(err)
	}
	checkAccounts(t, s)
}

// What does not fit is refused with a text that names it, and nothing changes:
// the version before can still open the database.
func TestMoveRefusesAccounts(t *testing.T) {
	for name, tc := range map[string]struct {
		change string
		want   []string // parts of the message
	}{
		"a column of users":          {"ALTER TABLE users ADD COLUMN department TEXT", []string{"users.department", "table of your own"}},
		"a generated column":         {"ALTER TABLE users ADD COLUMN shout TEXT AS (upper(username))", []string{"users.shout"}},
		"a column go-x has too":      {"ALTER TABLE users ADD COLUMN email TEXT", []string{"users.email"}},
		"a column of roles":          {"ALTER TABLE user_roles ADD COLUMN granted_by TEXT", []string{"user_roles.granted_by"}},
		"a column of identities":     {"ALTER TABLE user_identities ADD COLUMN label TEXT", []string{"user_identities.label"}},
		"a column of recovery codes": {"ALTER TABLE user_recovery_codes ADD COLUMN note TEXT", []string{"user_recovery_codes.note"}},

		"a reference to recovery codes": {"CREATE TABLE prints (code INTEGER REFERENCES user_recovery_codes (id))", []string{"table prints", "user_recovery_codes"}},
		"a trigger on recovery codes":   {"CREATE TRIGGER used AFTER UPDATE ON user_recovery_codes BEGIN DELETE FROM garden_notes; END", []string{"trigger used"}},
		"an index on recovery codes":    {"CREATE INDEX unused ON user_recovery_codes (used_at)", []string{"index unused"}},
		"a view of recovery codes":      {`CREATE VIEW codes AS SELECT count(*) AS n FROM "User_Recovery_Codes"`, []string{"view codes"}},

		"a table in the way":  {"CREATE TABLE Auth_Groups (id TEXT)", []string{"auth_groups", "rename"}},
		"an index in the way": {"CREATE INDEX user_roles_role ON garden_notes (body)", []string{"user_roles_role", "rename"}},

		"the name of the token index": {"CREATE INDEX auth_api_tokens_public_id ON garden_notes (body)", []string{"auth_api_tokens_public_id", "rename"}},

		"roles without an account":  {"INSERT INTO user_roles VALUES ('usr_gone', 'admin')", []string{"user_roles", "usr_gone"}},
		"identity without account":  {"INSERT INTO user_identities VALUES ('i', 's', 'usr_gone', 1)", []string{"user_identities", "usr_gone"}},
		"a code without an account": {"INSERT INTO user_recovery_codes (user_id, digest) VALUES ('usr_gone', x'00')", []string{"user_recovery_codes", "usr_gone"}},
		"an empty role":             {"INSERT INTO user_roles VALUES ('" + qUserID + "', '')", []string{qUserID, "empty role"}},

		"a view of disabled":      {"CREATE VIEW active AS SELECT id FROM users WHERE disabled = 0", []string{"view active", "disabled_at"}},
		"a quoted name":           {`CREATE VIEW active AS SELECT id FROM users WHERE "disabled" = 0`, []string{"view active", "disabled_at"}},
		"a trigger on disabled":   {"CREATE TRIGGER off AFTER UPDATE ON users WHEN new.disabled = 1 BEGIN SELECT 1; END", []string{"trigger off", "disabled_at"}},
		"a trigger of the column": {"CREATE TRIGGER off AFTER UPDATE OF disabled ON users BEGIN DELETE FROM garden_notes; END", []string{"trigger off", "disabled_at"}},
		"a view on another view":  {"CREATE VIEW people AS SELECT * FROM users; CREATE VIEW active AS SELECT id FROM people WHERE disabled = 0", []string{"view active", "disabled_at"}},
		"a trigger that disables": {"CREATE TRIGGER off AFTER INSERT ON garden_notes BEGIN UPDATE users SET disabled = 1; END", []string{"trigger off", "disabled_at"}},
		"a quoted name through a view": {`CREATE VIEW people AS SELECT * FROM users; CREATE TRIGGER off BEFORE INSERT ON garden_notes
			WHEN EXISTS (SELECT 1 FROM people WHERE id = new.author_id AND "disabled" = 1) BEGIN SELECT RAISE(ABORT, 'not allowed'); END`,
			[]string{"trigger off", "disabled_at"}},
		"an index on disabled":        {"CREATE INDEX off ON users (disabled)", []string{"index off", "disabled_at"}},
		"an index of enabled persons": {"CREATE INDEX off ON users (username) WHERE disabled = 0", []string{"index off", "disabled_at"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := accountsFile(t, tc.change)
			before := contents(t, file)
			err := moveAccounts(t, file)
			if err == nil {
				t.Fatal("not refused")
			}
			for _, part := range append(tc.want, "the accounts were not changed") {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%q does not say %q", err, part)
				}
			}
			sameContents(t, "after the refusal", contents(t, file), before)
		})
	}
}

// What an application may have added stays, and so do rows of its own tables
// that refer to nothing.
func TestMoveKeepsWhatFits(t *testing.T) {
	file := accountsFile(t,
		"CREATE VIEW people AS SELECT * FROM users",
		"CREATE INDEX users_shown ON users (display_name)",
		"CREATE TRIGGER noted AFTER INSERT ON garden_notes BEGIN UPDATE users SET updated_at = 1 WHERE id = new.author_id; END",
		"CREATE TABLE my_user_recovery_codes (id INTEGER PRIMARY KEY, disabled INTEGER, user_id TEXT REFERENCES users (id))",
		"INSERT INTO my_user_recovery_codes VALUES (1, 1, 'usr_gone')")
	if err := moveAccounts(t, file); err != nil {
		t.Fatal(err)
	}
	if got := fileTexts(t, file, "SELECT name FROM sqlite_master WHERE name IN ('people', 'users_shown', 'noted', 'my_user_recovery_codes')"); len(got) != 4 {
		t.Errorf("left: %q", got)
	}
	s, _ := serveAccounts(t, file)
	checkAccounts(t, s)
}

// A refusal also stops the migrations before this one, which have no way back
// either.
func TestMoveRefusesAccountsBeforeOlderMigrations(t *testing.T) {
	const own = "ALTER TABLE users ADD COLUMN department TEXT"
	file := oldFile(t, own)
	before := contents(t, file)
	err := migrateFile(t.Context(), file, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "users.department") {
		t.Fatalf("the start ended with %v", err)
	}
	sameContents(t, "after the refusal", contents(t, file), before)
	changeFile(t, file, "ALTER TABLE users DROP COLUMN department")
	checkOldFile(t, serveFile(t, file).Admin())
}

// A server that fails and is started again by itself makes a copy each time.
// Every copy that is kept is one that the version before can open.
func TestFailedMovesOfAccountsKeepOldCopies(t *testing.T) {
	// The view stops the last statement of the move.
	file := accountsFile(t, "CREATE VIEW active AS SELECT id FROM users WHERE disabled = 0")
	before := contents(t, file)
	for range 5 {
		if err := moveAccounts(t, file); err == nil {
			t.Fatal("not refused")
		}
	}
	sameContents(t, "after five failures", contents(t, file), before)
	copies, err := filepath.Glob(filepath.Join(store.SnapshotDir(file), "schema_migrations", "*.db"))
	if err != nil || len(copies) == 0 {
		t.Fatalf("no copies: %v", err)
	}
	for _, c := range copies {
		sameContents(t, filepath.Base(c), contents(t, c), before)
	}
	changeFile(t, file, "DROP VIEW active")
	s, _ := serveAccounts(t, file)
	checkAccounts(t, s)
}

// manyAccounts adds accounts, each with a role, an identity and ten recovery
// codes. Every tenth is disabled.
func manyAccounts(n int) []string {
	numbers := fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)", n)
	return []string{
		numbers + ` INSERT INTO users (id, username, display_name, password_hash, disabled, created_at, updated_at)
			SELECT printf('usr_02%024d', i), printf('person-%d', i), 'Person', 'x', i % 10 = 0, 1772700000000 + i, 1772700000000 + i FROM n`,
		numbers + ` INSERT INTO user_roles SELECT printf('usr_02%024d', i), 'viewer' FROM n`,
		numbers + ` INSERT INTO user_identities SELECT 'https://other.example.com', printf('subject-%d', i), printf('usr_02%024d', i), 1 FROM n`,
		numbers + `, c(k) AS (SELECT 1 UNION ALL SELECT k + 1 FROM c WHERE k < 10)
			INSERT INTO user_recovery_codes (user_id, digest, used_at) SELECT printf('usr_02%024d', i), randomblob(32), iif(k = 1, 5, 0) FROM n, c`,
	}
}

func TestMoveOfManyAccounts(t *testing.T) {
	const added = 10_000
	file := accountsFile(t, manyAccounts(added)...)
	const codes = `SELECT concat_ws(' ', user_id, hex(digest), used_at) FROM user_recovery_codes ORDER BY id`
	before := fileTexts(t, file, codes)
	start := time.Now()
	if err := moveAccounts(t, file); err != nil {
		t.Fatal(err)
	}
	t.Logf("the start with %d accounts took %s", added, time.Since(start))
	if after := fileTexts(t, file, codes); len(after) < 10*added || !slices.Equal(after, before) {
		t.Errorf("%d recovery codes before and %d after are not the same", len(before), len(after))
	}
	if n := fileTexts(t, file, "SELECT count(*) FROM users WHERE disabled_at <> 0 AND id LIKE 'usr_02%'"); n[0] != fmt.Sprint(added/10) {
		t.Errorf("%s accounts are disabled", n)
	}
}

// When the server is killed in the middle of the move, the next start does it
// again.
func TestKilledMoveOfAccounts(t *testing.T) {
	if file := os.Getenv(killFile); file != "" { // the process to be killed
		t.Fatal(migrateWith(t.Context(), accountsKey, file, slog.New(stopHere{slog.DiscardHandler, os.Getenv(killAt)})))
	}
	const hash = "SELECT password_hash FROM users WHERE id = '" + adminUserID + "'"
	for name, message := range map[string]string{
		"while copying": "accounts: no enabled administrator", "before the end": "accounts: moved to the tables",
	} {
		t.Run(name, func(t *testing.T) {
			// Enough that pages reach the disk before the end. Without a password
			// of an administrator the move has something to say half way.
			file := accountsFile(t, manyAccounts(10_000)...)
			password := fileTexts(t, file, hash)[0]
			changeFile(t, file, "UPDATE users SET password_hash = '' WHERE id IN (SELECT user_id FROM user_roles WHERE role = 'admin')")
			before := contents(t, file)
			killInMove(t, "TestKilledMoveOfAccounts", file, message)
			sameContents(t, "after the kill", contents(t, file), before)

			changeFile(t, file, "UPDATE users SET password_hash = '"+password+"' WHERE id IN (SELECT user_id FROM user_roles WHERE role = 'admin')",
				"PRAGMA foreign_keys = on; DELETE FROM users WHERE id LIKE 'usr_02%'")
			s, _ := serveAccounts(t, file)
			checkAccounts(t, s)
		})
	}
}

// Nobody is locked out by a refusal when no administrator can sign in: the
// start goes on and says so.
func TestMoveWarnsWithoutAdministrator(t *testing.T) {
	const warning = "no enabled administrator"
	for name, tc := range map[string]struct {
		change string
		warns  bool
	}{
		"a password":  {"DELETE FROM user_identities", false},
		"an identity": {"UPDATE users SET password_hash = ''; INSERT INTO user_identities VALUES ('i', 's', '" + adminUserID + "', 1)", false},
		"disabled":    {"UPDATE users SET disabled = 1", true},
		"no way in":   {"UPDATE users SET password_hash = ''; DELETE FROM user_identities", true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := migrateWith(t.Context(), accountsKey, accountsFile(t, tc.change), slog.New(slog.NewTextHandler(&out, nil))); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(out.String(), warning); got != tc.warns {
				t.Errorf("warned %t, want %t: %s", got, tc.warns, out.String())
			}
		})
	}
}

// Every change an administrator makes to an account raises its version, and the
// time it was disabled is that of the change that did it.
func TestAccountVersion(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var bob identity.User
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	path := "/api/v1/users/" + bob.ID
	stored := func() []string {
		return column(t, s, "SELECT version || ' ' || (disabled_at <> 0) FROM users WHERE id = '"+bob.ID+"'")
	}
	put := func(change map[string]any) {
		in := map[string]any{"username": "bob", "roles": []string{"admin"}}
		maps.Copy(in, change)
		admin.Put(http.StatusOK, path, in, nil)
	}
	at := func() string {
		return column(t, s, "SELECT disabled_at FROM users WHERE id = '"+bob.ID+"'")[0]
	}
	for i, step := range []struct {
		change func()
		want   string
	}{
		{func() {}, "1 0"},
		{func() { put(map[string]any{"display_name": "Bob"}) }, "2 0"},
		{func() {
			exec(t, s, "UPDATE users SET totp_enabled = 1 WHERE id = '"+bob.ID+"'")
			admin.Want(http.StatusNoContent, "POST", path+"/reset-two-factor", nil, nil)
		}, "3 0"},
		// Without a second factor the account itself does not change, but its
		// sessions and API tokens end.
		{func() {
			browser := s.SignIn("bob", apptest.AdminPassword)
			token := s.WithToken(browser.Token("*:*"))
			token.Want(http.StatusOK, "GET", myPreferences, nil, nil)
			admin.Want(http.StatusNoContent, "POST", path+"/reset-two-factor", nil, nil)
			browser.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
			token.Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
		}, "3 0"},
		// An update with what is stored changes nothing.
		{func() { put(map[string]any{"display_name": "Bob"}) }, "3 0"},
		{func() { put(map[string]any{"disabled": true}) }, "4 1"},
	} {
		if step.change(); stored()[0] != step.want {
			t.Errorf("step %d: %s, want %s", i, stored(), step.want)
		}
	}
	exec(t, s, "UPDATE users SET disabled_at = 7 WHERE id = '"+bob.ID+"'")
	put(map[string]any{"disabled": true, "display_name": "Robert"})
	if got := at(); got != "7" {
		t.Errorf("a later change moved the time it was disabled to %s", got)
	}
	put(nil)
	if got := at(); got != "0" {
		t.Errorf("enabled, but disabled at %s", got)
	}
}
