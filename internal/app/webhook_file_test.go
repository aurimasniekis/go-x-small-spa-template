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
	"path"
	"path/filepath"
	"testing"
	"time"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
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

// openOldFile starts a server on a copy of the file, after changing it with SQL.
func openOldFile(t *testing.T, change ...string) *apptest.Server {
	t.Helper()
	return serveFile(t, oldFile(t, change...))
}

// serveFile starts a server on a database with the key of the old file.
func serveFile(t *testing.T, file string) *apptest.Server {
	t.Helper()
	return apptest.New(t, func(c *config.Config) {
		c.Data.Database = file
		c.Secrets.MasterKey = gxconfig.NewSecret(base64.StdEncoding.EncodeToString([]byte(oldFileKey)))
	})
}

// oldFile returns a copy of the file, changed with SQL.
func oldFile(t *testing.T, change ...string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/webhooks-before-switch.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "old.sqlite")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	changeFile(t, file, change...)
	return file
}

// changeFile changes a database that no server has open.
func changeFile(t *testing.T, file string, change ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range change {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func march(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.UTC) }

func oldID(prefix string, n string) string { return prefix + "_01j0000000000000000000000" + n }

// oldDeliveries are the file's deliveries, newest first as the API lists them
// after the move.
func oldDeliveries() []publish.Delivery {
	d := func(n, hook, event, status string, attempts, response int, ms int64, lastError string, created time.Time) publish.Delivery {
		return publish.Delivery{ID: oldID("whd", n), WebhookID: hook, EventID: oldID("evt", n), EventType: event, Status: status,
			Attempts: attempts, ResponseStatus: response, DurationMS: ms, LastError: lastError, CreatedAt: created}
	}
	// It waited for a disabled webhook, and the move gives such ones up.
	waiting := d("6", lantern, "user.deleted", "dead", 0, 0, 0, "the webhook is disabled", march(5, 9))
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

// eventsLike are the names of the events that a filter matched before the
// switch, when it could have a * anywhere. "make init" can remove some events.
func eventsLike(t *testing.T, admin *apptest.Client, filter string) []string {
	t.Helper()
	var types list[publish.EventType]
	admin.Want(http.StatusOK, "GET", "/api/v1/event-types", nil, &types)
	var out []string
	for _, e := range types.Items {
		if ok, _ := path.Match(filter, e.Name); ok {
			out = append(out, e.Name)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no event is like %s", filter)
	}
	return out
}

// oldHooks are the file's webhooks, as the API lists them after the move, which
// replaces the filter *.created.
func oldHooks(t *testing.T, admin *apptest.Client) []publish.Webhook {
	t.Helper()
	return []publish.Webhook{
		{ID: harbor, Name: "Harbor sync", URL: "https://hooks.example.com/harbor", Enabled: true,
			EventTypes: []string{"user.created", "user.updated"}, Waiting: 1, SecretHint: "0001", TimeoutSeconds: 10, MaxAttempts: 8,
			LastStatus: "ok", LastDeliveryAt: march(3, 9), CreatedAt: march(1, 8), UpdatedAt: march(2, 8), Version: 2},
		{ID: lantern, Name: "Lantern bridge", URL: "https://hooks.example.com/lantern", Enabled: false,
			EventTypes: []string{"user.*"}, SecretHint: "0002", TimeoutSeconds: 10, MaxAttempts: 8,
			CreatedAt: march(1, 9), UpdatedAt: march(2, 9), Version: 3},
		{ID: meadow, Name: "Meadow relay", URL: "https://hooks.example.com/meadow", Enabled: true,
			EventTypes: eventsLike(t, admin, "*.created"), SecretHint: "0003", TimeoutSeconds: 30, MaxAttempts: 20,
			LastStatus: "ok", LastDeliveryAt: march(3, 10), CreatedAt: march(1, 10), UpdatedAt: march(1, 10), Version: 1},
		{ID: quill, Name: "Quill archive", URL: "https://hooks.example.com/quill", Enabled: true,
			EventTypes: []string{}, Waiting: 1, SecretHint: "0004", TimeoutSeconds: 7, MaxAttempts: 3,
			LastStatus: "failing", LastDeliveryAt: march(4, 11), CreatedAt: march(1, 11), UpdatedAt: march(2, 11), Version: 5},
	}
}

// checkOldFile compares every webhook and delivery with what the file holds.
func checkOldFile(t *testing.T, admin *apptest.Client) {
	t.Helper()
	var hooks list[publish.Webhook]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, &hooks)
	sameJSON(t, "webhooks", hooks.Items, oldHooks(t, admin))
	sameJSON(t, "deliveries", deliveries(admin, ""), oldDeliveries())
	for status, n := range map[string]int{"pending": 1, "succeeded": 2, "failed": 1, "dead": 2} {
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

// checkOldBodies compares the body of each delivery with what the file holds. A
// finished delivery is not sent again and the API does not return its body.
func checkOldBodies(t *testing.T, s *apptest.Server) {
	t.Helper()
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		var body string
		if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT CAST(v.body AS TEXT) FROM webhook_deliveries d JOIN webhook_events v ON v.id = d.event_id
			WHERE d.id = ?`, oldID("whd", n)).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != oldPayload(n) {
			t.Errorf("the body of delivery %s is %s", n, body)
		}
	}
}

func TestWebhooksFromBeforeTheSwitch(t *testing.T) {
	t.Parallel()
	s := openOldFile(t)
	admin := s.Admin()
	checkOldFile(t, admin)
	checkOldBodies(t, s)

	// Neither a finished nor a waiting delivery can be sent again.
	for _, n := range []string{"1", "5"} {
		admin.Want(http.StatusConflict, "POST", "/api/v1/webhook-deliveries/"+oldID("whd", n)+"/retry", nil, nil)
	}
	sameJSON(t, "deliveries after the refused retries", deliveries(admin, ""), oldDeliveries())
}

// What the file's deliveries send, and that its secrets sign it.
func TestSendingFromBeforeTheSwitch(t *testing.T) { checkSending(t, openOldFile(t)) }

func checkSending(t *testing.T, s *apptest.Server) {
	t.Helper()
	got := make(chan received, 10)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- received{r.Header, b}
	}))
	defer target.Close()
	admin := s.Admin()
	allowLoopback(admin, true)
	point := func(h publish.Webhook, enabled bool) {
		t.Helper()
		admin.Put(http.StatusOK, "/api/v1/webhooks/"+h.ID, map[string]any{"name": h.Name, "url": target.URL, "enabled": enabled,
			"event_types": h.EventTypes, "timeout_seconds": h.TimeoutSeconds, "max_attempts": h.MaxAttempts}, nil)
	}
	hooks := oldHooks(t, admin)
	for _, h := range hooks {
		point(h, h.Enabled)
	}
	arrived := func(secret string, r received) {
		t.Helper()
		if !verifies(secret, r.header.Get(publish.HeaderSignature), r.body, time.Now(), time.Minute) {
			t.Error("the stored secret does not sign")
		}
	}
	one := func() received {
		t.Helper()
		if len(got) != 1 {
			t.Fatalf("%d requests arrived, want 1", len(got))
		}
		return <-got
	}
	sent := func(r received, n, event, secret string) {
		t.Helper()
		arrived(secret, r)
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
		var d publish.Delivery
		admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+oldID("whd", n)+"/retry", nil, &d)
		if d.Status != "succeeded" || d.Attempts != 1 {
			t.Errorf("delivery %s after sending it again: %+v", n, d)
		}
	}

	// Each waiting delivery is sent once. The next attempt of the failed one is
	// in 2099, which is further ahead than any pause and taken for a clock error.
	sendDue(t, s)
	sendDue(t, s)
	if len(got) != 2 {
		t.Fatalf("%d requests arrived, want 2", len(got))
	}
	for range 2 {
		r := <-got
		if r.header.Get(config.Name+"-Delivery-Id") == oldID("whd", "5") {
			sent(r, "5", "user.updated", harborSecret)
		} else {
			sent(r, "4", "user.created", quillSecret)
		}
	}
	if d := deliveries(admin, "webhook_id="+lantern); len(d) != 1 || d[0].Status != "dead" || d[0].LastError != "the webhook is disabled" {
		t.Errorf("the delivery of the disabled webhook: %+v", d)
	}
	admin.Want(http.StatusConflict, "POST", "/api/v1/webhooks/"+lantern+"/test", nil, nil)

	// What was given up can be sent again, at once.
	s.Work()
	point(hooks[1], true)
	retry("6")
	sent(one(), "6", "user.deleted", lanternSecret)
	retry("3")
	sent(one(), "3", "user.updated", quillSecret)
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+meadow+"/test", nil, nil)
	arrived(meadowSecret, one())

	// The names that replaced the filter *.created match.
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	if d := deliveries(admin, "webhook_id="+meadow); len(d) != 3 || d[0].EventType != "user.created" {
		t.Errorf("deliveries for *.created: %+v", d)
	}
}

// A second start finds the file as the first one left it.
func TestSecondStartWithOldWebhooks(t *testing.T) {
	t.Parallel()
	s := openOldFile(t)
	admin := s.Admin()
	checkOldFile(t, admin)
	s.Restart()
	checkOldFile(t, admin)
	checkOldBodies(t, s)
}

func TestOldDeliveriesAndRetention(t *testing.T) {
	t.Parallel()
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
	// Otherwise the finished ones go, but not the one that was given up just now.
	keep(1)
	sameJSON(t, "deliveries still to be sent, or of today", deliveries(admin, ""), want[:3])
}
