package app_test

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// testdata/webhooks-before-switch.sqlite is a database with the schema of the
// template's own webhook code, before go-x webhook takes over its tables. The
// change that moves them must open it and find everything this file lists. Do
// not write it again from newer code. Its names are invented, also in the
// payloads, so that "make init" finds no name of the template in it. Its key and
// signing secrets are for this test only.
//
// How it was made, once: a throwaway test started the server of that time on an
// empty directory with oldFileKey as the master key, inserted the webhooks and
// deliveries with SQL, sealing the secrets with the server's keyring under
// "webhook:<id>", and kept the database. The template's name in the payloads
// was then replaced with "invented" and the file vacuumed.
const (
	oldFileKey    = "test-only-key-for-old-webhooks!!" // the 32 bytes of the master key
	harborSecret  = "whsec_test-only-harbor-0001"
	lanternSecret = "whsec_test-only-lantern-0002"
	meadowSecret  = "whsec_test-only-meadow-0003"
	quillSecret   = "whsec_test-only-quill-0004"

	harbor  = "whk_01j00000000000000000000001"
	lantern = "whk_01j00000000000000000000002"
	meadow  = "whk_01j00000000000000000000003"
	quill   = "whk_01j00000000000000000000004"
)

// openOldFile starts a server on a copy of the file.
func openOldFile(t *testing.T) *apptest.Server {
	t.Helper()
	b, err := os.ReadFile("testdata/webhooks-before-switch.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "old.sqlite")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return apptest.New(t, func(c *config.Config) {
		c.Data.Database = path
		c.Secrets.MasterKey = gxconfig.NewSecret(base64.StdEncoding.EncodeToString([]byte(oldFileKey)))
	})
}

func march(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.UTC) }

func oldID(prefix string, n string) string { return prefix + "_01j0000000000000000000000" + n }

// oldDeliveries are the file's deliveries, newest first as the API lists them.
func oldDeliveries() []publish.Delivery {
	d := func(n, hook, event, status string, attempts, response int, ms int64, lastError string, created time.Time) publish.Delivery {
		return publish.Delivery{ID: oldID("whd", n), WebhookID: hook, EventID: oldID("evt", n), EventType: event, Status: status,
			Attempts: attempts, ResponseStatus: response, DurationMS: ms, LastError: lastError, CreatedAt: created}
	}
	waiting := d("6", lantern, "user.deleted", "pending", 0, 0, 0, "", march(5, 9))
	waiting.NextAttemptAt = march(5, 9)
	pending := d("5", harbor, "user.updated", "pending", 0, 0, 0, "", march(5, 8))
	pending.NextAttemptAt = march(5, 8)
	failed := d("4", quill, "user.created", "failed", 2, 500, 27, "the endpoint answered 500", march(4, 11))
	failed.NextAttemptAt = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	dead := d("3", quill, "user.updated", "dead", 3, 503, 45, "the endpoint answered 503", march(4, 8))
	second := d("2", meadow, "user.created", "succeeded", 2, 204, 31, "", march(3, 10))
	second.DeliveredAt = march(3, 10)
	first := d("1", harbor, "user.created", "succeeded", 1, 200, 12, "", march(3, 9))
	first.DeliveredAt = march(3, 9)
	return []publish.Delivery{waiting, pending, failed, dead, second, first}
}

func sameJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	g, err := json.MarshalIndent(got, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	w, err := json.MarshalIndent(want, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if string(g) != string(w) {
		t.Errorf("%s:\ngot  %s\nwant %s", what, g, w)
	}
}

func deliveries(c *apptest.Client, query string) []publish.Delivery {
	var l list[publish.Delivery]
	c.Want(http.StatusOK, "GET", "/api/v1/webhook-deliveries?limit=100&"+query, nil, &l)
	return l.Items
}

// oldHooks are the file's webhooks, as the API lists them.
func oldHooks() []publish.Webhook {
	return []publish.Webhook{
		{ID: harbor, Name: "Harbor sync", URL: "https://hooks.example.com/harbor", Enabled: true,
			EventTypes: []string{"user.created", "user.updated"}, SecretHint: "0001", TimeoutSeconds: 10, MaxAttempts: 8,
			LastStatus: "ok", LastDeliveryAt: march(3, 9), CreatedAt: march(1, 8), UpdatedAt: march(2, 8), Version: 2},
		{ID: lantern, Name: "Lantern bridge", URL: "https://hooks.example.com/lantern", Enabled: false,
			EventTypes: []string{"user.*"}, SecretHint: "0002", TimeoutSeconds: 10, MaxAttempts: 8,
			CreatedAt: march(1, 9), UpdatedAt: march(2, 9), Version: 3},
		{ID: meadow, Name: "Meadow relay", URL: "https://hooks.example.com/meadow", Enabled: true,
			EventTypes: []string{"*.created"}, SecretHint: "0003", TimeoutSeconds: 30, MaxAttempts: 20,
			LastStatus: "ok", LastDeliveryAt: march(3, 10), CreatedAt: march(1, 10), UpdatedAt: march(1, 10), Version: 1},
		{ID: quill, Name: "Quill archive", URL: "https://hooks.example.com/quill", Enabled: true,
			EventTypes: []string{}, SecretHint: "0004", TimeoutSeconds: 7, MaxAttempts: 3,
			LastStatus: "failing", LastDeliveryAt: march(4, 11), CreatedAt: march(1, 11), UpdatedAt: march(2, 11), Version: 5},
	}
}

// checkOldFile compares every webhook and delivery with what the file holds.
func checkOldFile(t *testing.T, admin *apptest.Client) {
	t.Helper()
	var hooks list[publish.Webhook]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, &hooks)
	sameJSON(t, "webhooks", hooks.Items, oldHooks())
	sameJSON(t, "deliveries", deliveries(admin, ""), oldDeliveries())
	for status, n := range map[string]int{"pending": 2, "succeeded": 2, "failed": 1, "dead": 1} {
		if got := deliveries(admin, "status="+status); len(got) != n {
			t.Errorf("%d %s deliveries, want %d", len(got), status, n)
		}
	}
}

// oldPayload is the body of the file's delivery n, byte for byte.
func oldPayload(n string) string {
	for _, d := range oldDeliveries() {
		if d.ID == oldID("whd", n) {
			return fmt.Sprintf(`{"id":"%s","source":"invented","type":"invented.%s.v1","subject":"usr_invented",`+
				`"time":"%s","specversion":"1.0","data":{"id":"usr_invented","name":"Nora Example"}}`,
				d.EventID, d.EventType, d.CreatedAt.Format(time.RFC3339))
		}
	}
	return ""
}

// stored reports whether a value anywhere in the database is exactly these
// bytes. A finished delivery is never sent again and the API does not return
// its body, and no table is named here because the switch renames them.
func stored(t *testing.T, s *apptest.Server, value string) bool {
	t.Helper()
	type column struct{ table, name string }
	rows, err := s.Store.Read().QueryContext(t.Context(),
		`SELECT m.name, c.name FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table'`)
	columns, err := store.Collect(rows, err, func(r *sql.Rows) (c column, err error) {
		return c, r.Scan(&c.table, &c.name)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range columns {
		var found bool
		if err := s.Store.Read().QueryRowContext(t.Context(), fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %q WHERE CAST(%q AS BLOB) = ?)`,
			c.table, c.name), []byte(value)).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found {
			return true
		}
	}
	return false
}

func TestWebhooksFromBeforeTheSwitch(t *testing.T) {
	s := openOldFile(t)
	admin := s.Admin()
	checkOldFile(t, admin)
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		if !stored(t, s, oldPayload(n)) {
			t.Errorf("the body of delivery %s is not what it was", n)
		}
	}

	// Neither a finished nor a waiting delivery can be sent again.
	for _, n := range []string{"1", "5"} {
		admin.Want(http.StatusConflict, "POST", "/api/v1/webhook-deliveries/"+oldID("whd", n)+"/retry", nil, nil)
	}
	sameJSON(t, "deliveries after the refused retries", deliveries(admin, ""), oldDeliveries())
}

// What the file's deliveries send, and that its secrets sign it.
func TestSendingFromBeforeTheSwitch(t *testing.T) {
	got := make(chan received, 10)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- received{r.Header, b}
	}))
	defer target.Close()
	s := openOldFile(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	point := func(h publish.Webhook, enabled bool) {
		t.Helper()
		admin.Put(http.StatusOK, "/api/v1/webhooks/"+h.ID, map[string]any{"name": h.Name, "url": target.URL, "enabled": enabled,
			"event_types": h.EventTypes, "timeout_seconds": h.TimeoutSeconds, "max_attempts": h.MaxAttempts}, nil)
	}
	for _, h := range oldHooks() {
		point(h, h.Enabled)
	}
	arrived := func(secret string) received {
		t.Helper()
		if len(got) != 1 {
			t.Fatalf("%d requests arrived, want 1", len(got))
		}
		r := <-got
		if !publish.Verify(secret, r.header.Get(publish.HeaderSignature), r.body, time.Now(), time.Minute) {
			t.Error("the stored secret does not sign")
		}
		return r
	}
	sent := func(n, event, secret string) {
		t.Helper()
		r := arrived(secret)
		for name, want := range map[string]string{
			config.Name + "-Delivery-Id": oldID("whd", n), config.Name + "-Event-Id": oldID("evt", n),
			config.Name + "-Event-Type": event, "Content-Type": "application/json",
		} {
			if v := r.header.Get(name); v != want {
				t.Errorf("delivery %s: %s is %q, want %q", n, name, v, want)
			}
		}
		if string(r.body) != oldPayload(n) {
			t.Errorf("delivery %s sent %s", n, r.body)
		}
	}
	retry := func(n string) {
		t.Helper()
		admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+oldID("whd", n)+"/retry", nil, nil)
	}

	// Only the waiting delivery of an enabled webhook is due: the failed one
	// waits for its time, and the one of the disabled webhook is given up.
	if err := s.Webhooks.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent("5", "user.updated", harborSecret)
	sameJSON(t, "the failed delivery before its time", deliveries(admin, "status=failed"), oldDeliveries()[2:3])
	if d := deliveries(admin, "webhook_id="+lantern); len(d) != 1 || d[0].Status != "dead" || d[0].LastError != "the webhook is disabled" {
		t.Errorf("the delivery of the disabled webhook: %+v", d)
	}
	admin.Want(http.StatusConflict, "POST", "/api/v1/webhooks/"+lantern+"/test", nil, nil)

	// A given up and a failed delivery can be sent again, at once.
	point(oldHooks()[1], true)
	retry("6")
	sent("6", "user.deleted", lanternSecret)
	retry("3")
	sent("3", "user.updated", quillSecret)
	retry("4")
	sent("4", "user.created", quillSecret)
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+meadow+"/test", nil, nil)
	arrived(meadowSecret)

	// The stored *.created filter still matches.
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	if d := deliveries(admin, "webhook_id="+meadow); len(d) != 3 || d[0].EventType != "user.created" || d[0].Status != "pending" {
		t.Errorf("deliveries for *.created: %+v", d)
	}
}

// A second start finds the file as the first one left it.
func TestSecondStartWithOldWebhooks(t *testing.T) {
	s := openOldFile(t)
	admin := s.Admin()
	checkOldFile(t, admin)
	s.Restart()
	checkOldFile(t, admin)
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		if !stored(t, s, oldPayload(n)) {
			t.Errorf("the body of delivery %s is not what it was", n)
		}
	}
}

func TestOldDeliveriesAndRetention(t *testing.T) {
	s := openOldFile(t)
	admin := s.Admin()
	keep := func(days int) {
		t.Helper()
		admin.Put(http.StatusOK, "/api/v1/settings/retention", map[string]any{"audit_days": 0, "mcp_days": 0, "deliveries_days": days}, nil)
		if err := app.Retain(t.Context(), s.App); err != nil {
			t.Fatal(err)
		}
	}
	// 0 days keeps everything, however old.
	keep(0)
	want := oldDeliveries()
	sameJSON(t, "deliveries kept forever", deliveries(admin, ""), want)
	// Otherwise the finished ones go: succeeded and dead.
	keep(1)
	sameJSON(t, "deliveries still to be sent", deliveries(admin, ""), want[:3])
}
