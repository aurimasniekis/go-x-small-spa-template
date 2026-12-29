package app_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// What is queued for a webhook that was turned off since waits, and is sent
// once it is on again. Events that happen meanwhile are not for it.
func TestDeliveryOfDisabledWebhook(t *testing.T) {
	t.Parallel()
	calls := make(chan string, 10)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		calls <- r.Header.Get(config.Name + "-Delivery-Id")
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	hook := map[string]any{"name": "Off later", "url": target.URL, "enabled": true, "event_types": []string{"user.*"}}
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	hook["enabled"] = false
	admin.Put(http.StatusOK, "/api/v1/webhooks/"+w.ID, hook, &w)
	if w.Waiting != 1 {
		t.Errorf("%d events wait, want 1", w.Waiting)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("eve", "viewer"), nil)

	sendDue(t, s)
	time.Sleep(50 * time.Millisecond)
	d := deliveries(admin, "webhook_id="+w.ID)
	if len(calls) != 0 || len(d) != 1 || d[0].Status != "pending" || d[0].Attempts != 0 {
		t.Fatalf("while it is disabled: %d requests, %+v", len(calls), d)
	}

	hook["enabled"] = true
	admin.Put(http.StatusOK, "/api/v1/webhooks/"+w.ID, hook, nil)
	sendDue(t, s)
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks/"+w.ID, nil, &w)
	if len(calls) != 1 || <-calls != d[0].ID || w.Waiting != 0 {
		t.Errorf("after it was enabled: %d more requests, %d wait", len(calls), w.Waiting)
	}
}
