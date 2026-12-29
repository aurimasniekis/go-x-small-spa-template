package app_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// webhookTo adds a webhook for user events and allows its address.
func webhookTo(t *testing.T, admin *apptest.Client, url string, more map[string]any) (w publish.Webhook) {
	t.Helper()
	allowLoopback(admin, true)
	hook := map[string]any{"name": "Receiver", "url": url, "enabled": true, "event_types": []string{"user.*"}}
	for k, v := range more {
		hook[k] = v
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	return w
}

// The answer says whether a delivery arrived: a redirect is not followed and
// is no success.
func TestDeliveryByAnswer(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a redirect was followed") }))
	defer other.Close()
	answer := http.StatusOK
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", other.URL)
		w.WriteHeader(answer)
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	w := webhookTo(t, admin, target.URL, nil)
	s.Work()
	for _, tc := range []struct {
		answer int
		status string
	}{{http.StatusNoContent, "succeeded"}, {http.StatusFound, "failed"}, {http.StatusPermanentRedirect, "failed"}, {http.StatusBadRequest, "failed"}, {http.StatusGone, "dead"}} {
		answer = tc.answer
		start := time.Now().Add(-time.Second)
		var d publish.Delivery
		admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d)
		if d.Status != tc.status || d.ResponseStatus != tc.answer || d.Attempts != 1 {
			t.Errorf("answered %d: %+v", tc.answer, d)
		}
		if delivered := !d.DeliveredAt.IsZero(); delivered != (tc.status == "succeeded") || delivered && (d.DeliveredAt.Before(start) || d.DeliveredAt.After(time.Now())) {
			t.Errorf("answered %d: delivered at %v", tc.answer, d.DeliveredAt)
		}
	}
	if calls.Load() != 5 {
		t.Errorf("%d requests, want 5", calls.Load())
	}
}

// The pause grows to six hours and no further.
func TestWebhookPauseEnds(t *testing.T) {
	t.Parallel()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	webhookTo(t, admin, target.URL, map[string]any{"max_attempts": 20})
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	for _, tc := range []struct {
		before string
		pause  time.Duration
	}{{"9", 30 * time.Second << 9}, {"10", 6 * time.Hour}, {"18", 6 * time.Hour}} {
		exec(t, s, `UPDATE webhook_deliveries SET next_at = 1, attempts = `+tc.before)
		start := time.Now()
		sendDue(t, s)
		if got := deliveries(admin, "")[0].NextAttemptAt.Sub(start); got < tc.pause-time.Second || got > tc.pause+20*time.Second {
			t.Errorf("after %s attempts and one more the next is in %v, want %v", tc.before, got, tc.pause)
		}
	}
}

// The settings are asked at every attempt, also for what waits already: when
// they forbid the address, and when they cannot be read, the attempt fails and
// counts.
func TestSettingsAtEveryAttempt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *apptest.Server, *apptest.Client)
	}{
		{"plain HTTP forbidden", func(_ *testing.T, _ *apptest.Server, admin *apptest.Client) {
			admin.Put(http.StatusOK, "/api/v1/settings/webhooks", map[string]any{"allow_http": false, "allowed_networks": []string{"127.0.0.0/8"}}, nil)
		}},
		{"settings that cannot be read", func(t *testing.T, s *apptest.Server, _ *apptest.Client) {
			exec(t, s, `UPDATE settings SET value = '[]' WHERE section = 'webhooks'`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer target.Close()
			s := apptest.New(t)
			admin := s.Admin()
			w := webhookTo(t, admin, target.URL, map[string]any{"max_attempts": 2})
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
			tc.change(t, s, admin)
			for i, status := range []string{"failed", "dead"} {
				makeDue(t, s)
				sendDue(t, s)
				if d := deliveries(admin, "webhook_id="+w.ID); len(d) != 1 || d[0].Status != status || d[0].Attempts != i+1 || d[0].LastError == "" {
					t.Errorf("after attempt %d: %+v", i+1, d)
				}
			}
			if calls.Load() != 0 {
				t.Error("the receiver was called")
			}
		})
	}
}

// A webhook whose address the settings forbid by now can still be turned off
// and renamed. Turning it on again needs an allowed address.
func TestForbiddenWebhookCanBeTurnedOff(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	w := webhookTo(t, admin, "http://127.0.0.1:9", nil)
	allowLoopback(admin, false)
	path := "/api/v1/webhooks/" + w.ID
	hook := map[string]any{"name": "Renamed", "url": w.URL, "enabled": false, "event_types": w.EventTypes}
	admin.Put(http.StatusOK, path, hook, &w)
	if w.Enabled || w.Name != "Renamed" {
		t.Errorf("changed to %+v", w)
	}
	hook["enabled"] = true
	admin.Put(http.StatusUnprocessableEntity, path, hook, nil)
}

// A test answers after a limited time also when nothing was sent, and the
// delivery is sent later.
func TestWebhookTestStillWaiting(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	w := webhookTo(t, admin, target.URL, map[string]any{"timeout_seconds": 1})
	start := time.Now()
	var d publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d) // no worker runs
	if d.Status != "pending" || d.Attempts != 0 || time.Since(start) > 20*time.Second {
		t.Errorf("after %v: %+v", time.Since(start), d)
	}
	sendDue(t, s)
	if got := deliveries(admin, "status=succeeded"); len(got) != 1 || got[0].ID != d.ID || calls.Load() != 1 {
		t.Errorf("%d requests: %+v", calls.Load(), got)
	}
}

// "Send again" for a delivery that is on its way at that moment does not send
// it twice: it returns how that attempt ends.
func TestRetryWhileSending(t *testing.T) {
	t.Parallel()
	arrived, release := make(chan struct{}, 10), make(chan struct{})
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		arrived <- struct{}{}
		<-release
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	webhookTo(t, admin, target.URL, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	sendDue(t, s)
	first := deliveries(admin, "status=failed")
	if len(first) != 1 {
		t.Fatalf("after the first attempt: %+v", first)
	}
	makeDue(t, s)
	s.Work()
	<-arrived
	if d := deliveries(admin, "status=failed"); len(d) != 1 || d[0].Attempts != 1 { // the second is not counted before it ends
		t.Errorf("while it is sent: %+v", d)
	}
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	var d publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+first[0].ID+"/retry", nil, &d)
	if d.Status != "succeeded" || d.Attempts != 2 || calls.Load() != 2 {
		t.Errorf("%d requests: %+v", calls.Load(), d)
	}
}

// Sending again starts the count over also for one that is not given up yet.
func TestRetryStartsOver(t *testing.T) {
	t.Parallel()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	webhookTo(t, admin, target.URL, map[string]any{"max_attempts": 3})
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	for range 2 {
		makeDue(t, s)
		sendDue(t, s)
	}
	d := deliveries(admin, "status=failed")
	if len(d) != 1 || d[0].Attempts != 2 {
		t.Fatalf("before: %+v", d)
	}
	s.Work()
	var again publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+d[0].ID+"/retry", nil, &again)
	if again.Status != "failed" || again.Attempts != 1 {
		t.Errorf("after sending it again: %+v", again)
	}
}

// The signing secret is in no column as it is.
func TestStoredSecretIsSealed(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	var w struct {
		publish.Webhook
		Secret string `json:"secret"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "Sealed", "url": "https://hooks.example.com", "enabled": true, "event_types": []string{}}, &w)
	if !strings.HasPrefix(w.Secret, "whsec_") {
		t.Fatal("no secret")
	}
	var plain int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM webhook_endpoints WHERE instr(secret, CAST(?1 AS BLOB)) > 0 OR instr(CAST(url || events || description AS BLOB), CAST(?1 AS BLOB)) > 0`,
		w.Secret).Scan(&plain); err != nil || plain != 0 {
		t.Errorf("the secret is stored as it is: %v", err)
	}
}
