package app_test

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/keyring"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// migrateFile opens a database as the server does, and closes it.
func migrateFile(ctx context.Context, file string, log *slog.Logger) error {
	return migrateWith(ctx, oldFileKey, file, log)
}

func migrateWith(ctx context.Context, key, file string, log *slog.Logger) error {
	kek, err := keyring.NewLocalWrapper([]byte(key))
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, file, kek, log, app.EventNames())
	if err != nil {
		return err
	}
	return st.Close()
}

// contents are all rows of all tables of a database, and how these are made.
func contents(t *testing.T, file string) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	out := map[string]string{"schema": strings.Join(texts(t, db, `SELECT type || ' ' || name || ' ' || coalesce(sql, '') FROM sqlite_master ORDER BY type, name`), "\n")}
	for _, table := range texts(t, db, `SELECT name FROM sqlite_master WHERE type = 'table'`) {
		columns := texts(t, db, `SELECT 'quote("' || name || '")' FROM pragma_table_info('`+table+`')`)
		rows := texts(t, db, `SELECT `+strings.Join(columns, " || ',' || ")+` FROM "`+table+`"`)
		slices.Sort(rows)
		out[table] = strings.Join(rows, "\n")
	}
	return out
}

func texts(t *testing.T, db *sql.DB, query string) (out []string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sameContents(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got[name] != want[name] {
			t.Errorf("%s: %s is not what it was", what, name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%s: %d tables, want %d", what, len(got), len(want))
	}
}

// The move replaces filters by the events they match. It runs before there are
// modules to ask, so the names it gets have to be those of all of them.
func TestMigrationsKnowAllEvents(t *testing.T) {
	t.Parallel()
	got, want := app.EventNames(), app.ModuleEvents(apptest.New(t).App)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the migrations know %q, the modules have %q", got, want)
	}
}

func TestMoveWithoutWebhooks(t *testing.T) {
	t.Parallel()
	s := openOldFile(t, `DELETE FROM webhook_deliveries`, `DELETE FROM webhooks`)
	admin := s.Admin()
	var hooks list[publish.Webhook]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, &hooks)
	if len(hooks.Items) != 0 || len(deliveries(admin, "")) != 0 {
		t.Errorf("webhooks: %+v", hooks.Items)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "First", "url": "https://hooks.example.com", "enabled": true,
		"event_types": []string{}}, nil)
}

// manyDeliveries adds deliveries of 1 KB, in every state, to the webhooks.
func manyDeliveries(n int) string {
	return fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO webhook_deliveries (id, webhook_id, event_id, event_type, payload, status, attempts, next_attempt_at, response_status, duration_ms, last_error, created_at, delivered_at)
		SELECT printf('whd_02%%024d', i), printf('whk_01j0000000000000000000000%%d', 1 + i %% 4), printf('evt_02%%024d', i / 4), 'user.created',
			CAST(json_object('n', i / 4, 'text', printf('%%.1000c', 'x')) AS BLOB), CASE i / 4 %% 4 WHEN 0 THEN 'pending' WHEN 1 THEN 'failed' WHEN 2 THEN 'succeeded' ELSE 'dead' END,
			i / 4 %% 4, 1772700000000 + i, 200, 5, '', 1772700000000 + i, iif(i / 4 %% 4 = 2, 1772700000000 + i, 0) FROM n`, n)
}

// Events go to several webhooks: their body is stored once, and is still that
// of each delivery.
func TestMoveOfManyDeliveries(t *testing.T) {
	t.Parallel()
	const added = 40_000
	file := oldFile(t, manyDeliveries(added))
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	before := texts(t, db, `SELECT concat_ws(' ', d.id, d.webhook_id, d.event_id, d.event_type, CASE WHEN w.enabled = 0 AND status IN ('pending', 'failed') THEN 'failed'
		WHEN status = 'dead' THEN 'failed' WHEN status = 'failed' THEN 'pending' ELSE status END, d.attempts, d.next_attempt_at, d.created_at, CAST(d.payload AS TEXT))
		FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id ORDER BY d.id`)

	start := time.Now()
	if err := migrateFile(t.Context(), file, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	t.Logf("the start with %d deliveries took %s", len(before), time.Since(start))

	after := texts(t, db, `SELECT concat_ws(' ', d.id, d.endpoint_id, d.event_id, v.type, d.state, d.attempts, d.next_at, d.created_at, CAST(v.body AS TEXT))
		FROM webhook_deliveries d JOIN webhook_events v ON v.id = d.event_id ORDER BY d.id`)
	if len(before) != added+6 || !slices.Equal(before, after) {
		t.Errorf("%d deliveries before and %d after are not the same", len(before), len(after))
	}
	if broken := texts(t, db, `SELECT "table" FROM pragma_foreign_key_check`); len(broken) != 0 {
		t.Errorf("rows without what they refer to: %q", broken)
	}
}

// A move that fails leaves the database as it was, so that the version before
// can still open it, and works once the cause is gone.
func TestFailedMoveChangesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, breaks, repairs, message string }{
		{
			"an event with two bodies", `UPDATE webhook_deliveries SET event_id = 'evt_01j00000000000000000000002' WHERE id = 'whd_01j00000000000000000000001'`,
			`UPDATE webhook_deliveries SET event_id = 'evt_01j00000000000000000000001' WHERE id = 'whd_01j00000000000000000000001'`, "different type or body",
		},
		{
			"filters that are no list", `UPDATE webhooks SET event_types = '{}' WHERE id = '` + meadow + `'`,
			`UPDATE webhooks SET event_types = '["*.created"]' WHERE id = '` + meadow + `'`, "event filters",
		},
		{"a table in the way", `CREATE TABLE webhook_attempts (id TEXT)`, `DROP TABLE webhook_attempts`, "webhook_attempts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := oldFile(t, tc.breaks)
			before := contents(t, file)
			for range 2 {
				err := migrateFile(t.Context(), file, slog.New(slog.DiscardHandler))
				if err == nil || !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("the move ended with %v", err)
				}
				sameContents(t, "after the failure", contents(t, file), before)
			}
			changeFile(t, file, tc.repairs)
			s := serveFile(t, file)
			checkOldFile(t, s.Admin())
			checkOldBodies(t, s)
		})
	}
}

// Deliveries whose webhook is gone have no address. They do not stop the move.
func TestMoveDropsDeliveriesWithoutWebhook(t *testing.T) {
	t.Parallel()
	s := openOldFile(t, `PRAGMA foreign_keys = off`, `INSERT INTO webhook_deliveries (id, webhook_id, event_id, event_type, payload, status, attempts, next_attempt_at, created_at)
		VALUES ('whd_01j00000000000000000000007', 'whk_gone', 'evt_01j00000000000000000000007', 'user.created', CAST('{}' AS BLOB), 'pending', 0, 1, 1)`)
	checkOldFile(t, s.Admin())
	checkOldBodies(t, s)
}

// Every stored webhook has a form after the move that can be changed and turned
// off. It never gets events that it did not get before.
func TestMoveAdaptsWebhooks(t *testing.T) {
	t.Parallel()
	many := func(filter string) string { return `["` + strings.Repeat(filter+`","`, 100) + filter + `"]` }
	users := []string{"user.created", "user.updated", "user.deleted"}
	for _, tc := range []struct {
		name, filters, url string
		want               []string // nil: matches nothing
		wantURL            string
	}{
		{"a fragment", `["user.*"]`, "https://hooks.example.com/a?b=c#part", []string{"user.*"}, "https://hooks.example.com/a?b=c"},
		{"a pattern", `["user.[cd]*", "user.updated"]`, "https://hooks.example.com", []string{"user.created", "user.deleted", "user.updated"}, ""},
		{"a prefix without a dot", `["use*"]`, "https://hooks.example.com", users, ""},
		{"too many", many("user.created"), "https://hooks.example.com", []string{"user.created"}, ""},
		{"a long name", `["` + strings.Repeat("a", 256) + `", "user.updated"]`, "https://hooks.example.com", []string{"user.updated"}, ""},
		{"nothing matches", `["user.?"]`, "https://hooks.example.com", nil, ""},
		{"a long address", `["*"]`, "https://hooks.example.com/" + strings.Repeat("é", 1100), []string{"*"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openOldFile(t, `UPDATE webhooks SET url = '`+tc.url+`', event_types = '`+tc.filters+`' WHERE id = '`+harbor+`'`)
			admin := s.Admin()
			path := "/api/v1/webhooks/" + harbor
			var w publish.Webhook
			admin.Want(http.StatusOK, "GET", path, nil, &w)
			if tc.wantURL == "" {
				tc.wantURL = tc.url
			}
			if w.URL != tc.wantURL || w.Enabled != (tc.want != nil) || w.Waiting != 1 {
				t.Errorf("after the move: %+v", w)
			}
			slices.Sort(w.EventTypes)
			slices.Sort(tc.want)
			if tc.want != nil && !slices.Equal(w.EventTypes, tc.want) {
				t.Errorf("filters: %q, want %q", w.EventTypes, tc.want)
			}
			for _, enabled := range []bool{false, true} {
				admin.Put(http.StatusOK, path, map[string]any{"name": "Changed", "url": w.URL, "enabled": enabled, "event_types": w.EventTypes}, &w)
			}
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
			gets := slices.ContainsFunc(tc.want, func(f string) bool { return f == "*" || f == "user.*" || f == "user.created" })
			if d := deliveries(admin, "webhook_id="+harbor); (len(d) == 3) != gets {
				t.Errorf("deliveries after user.created: %+v", d)
			}
		})
	}
}

// stopHere blocks the move at a message that it logs inside its transaction.
type stopHere struct {
	slog.Handler
	message string
}

func (h stopHere) Handle(_ context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, h.message) {
		fmt.Println("stopped inside the move")
		select {}
	}
	return nil
}
func (h stopHere) Enabled(context.Context, slog.Level) bool { return true }
func (h stopHere) WithAttrs([]slog.Attr) slog.Handler       { return h }

const killFile, killAt = "TEST_MOVE_FILE", "TEST_MOVE_STOP_AT"

// killInMove runs a test in another process, which moves the file, and kills it
// at a message that it logs inside the transaction.
func killInMove(t *testing.T, test, file, message string) {
	t.Helper()
	cmd := osexec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+test+"$") //nolint:gosec // the test that asks for it
	cmd.Env = append(os.Environ(), killFile+"="+file, killAt+"="+message)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if kill := cmd.Process.Kill(); kill != nil {
		t.Fatal(kill)
	}
	_, _ = io.Copy(io.Discard, out)
	_ = cmd.Wait() // it says that it was killed
	if err != nil || !strings.HasPrefix(line, "stopped inside the move") {
		t.Fatalf("the other process said %q: %v", line, err)
	}
}

// When the server is killed in the middle of the move, the next start does it
// again: every delivery is there, and what waits is sent once.
func TestKilledMove(t *testing.T) {
	t.Parallel()
	if file := os.Getenv(killFile); file != "" { // the process to be killed
		t.Fatal(migrateFile(t.Context(), file, slog.New(stopHere{slog.DiscardHandler, os.Getenv(killAt)})))
	}
	for name, message := range map[string]string{
		"while copying": "webhooks: replaced event filters", "before the end": "webhooks: moved to the new tables",
	} {
		t.Run(name, func(t *testing.T) {
			// Enough that pages reach the disk before the end.
			file := oldFile(t, manyDeliveries(10_000))
			before := contents(t, file)
			killInMove(t, "TestKilledMove", file, message)
			sameContents(t, "after the kill", contents(t, file), before)

			changeFile(t, file, `DELETE FROM webhook_deliveries WHERE id LIKE 'whd_02%'`)
			s := serveFile(t, file)
			checkOldFile(t, s.Admin())
			checkOldBodies(t, s)
			checkSending(t, s)
		})
	}
}
