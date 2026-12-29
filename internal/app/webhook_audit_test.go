package app_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// A test and a delivery sent again send data out: each is in the audit log
// before it is sent, and when the entry cannot be written nothing is sent.
func TestWebhookSendingIsAudited(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	w := webhookTo(t, admin, target.URL+"/hook?token=hidden", nil)

	entries := func(action string) list[auditEvent] {
		t.Helper()
		var log list[auditEvent]
		admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action="+action, nil, &log)
		return log
	}
	refuse := func(action string) {
		exec(t, s, "CREATE TRIGGER no_entry BEFORE INSERT ON audit_events WHEN new.action = '"+action+"' BEGIN SELECT RAISE(ABORT, 'no entry'); END")
	}

	s.Work()
	refuse("webhook.test")
	admin.Want(http.StatusInternalServerError, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, nil)
	if d := deliveries(admin, ""); len(d) != 0 {
		t.Fatalf("queued without an entry: %+v", d)
	}
	exec(t, s, "DROP TRIGGER no_entry")
	var d publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d)

	refuse("webhook.retry")
	admin.Want(http.StatusInternalServerError, "POST", "/api/v1/webhook-deliveries/"+d.ID+"/retry", nil, nil)
	if now := deliveries(admin, ""); len(now) != 1 || now[0].Attempts != 1 || !now[0].NextAttemptAt.Equal(d.NextAttemptAt) {
		t.Fatalf("changed without an entry: %+v, was %+v", now, d)
	}
	if calls.Load() != 1 {
		t.Fatalf("%d requests, want only that of the test", calls.Load())
	}
	exec(t, s, "DROP TRIGGER no_entry")
	admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+d.ID+"/retry", nil, nil)

	for _, action := range []string{"webhook.test", "webhook.retry"} {
		log := entries(action)
		if len(log.Items) != 1 {
			t.Fatalf("%s: %+v", action, log.Items)
		}
		ev := log.Items[0]
		if ev.Outcome != "success" || ev.Target.ID != w.ID || ev.Details["delivery_id"] != d.ID || ev.Details["event_id"] != d.EventID {
			t.Errorf("%s: %+v", action, ev)
		}
		if url, _ := ev.Details["url"].(string); url != target.URL {
			t.Errorf("%s: url %q, want only the scheme and host %q", action, url, target.URL)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("%d requests, want 2", calls.Load())
	}
}
