package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// The delivery worker writes without a request: a delivery queued for a
// webhook that was turned off since is given up.
func TestDeliveryOfDisabledWebhook(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	hook := map[string]any{"name": "Off later", "url": "https://hooks.example.com/a", "enabled": true, "event_types": []string{"user.*"}}
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	hook["enabled"] = false
	admin.Put(http.StatusOK, "/api/v1/webhooks/"+w.ID, hook, nil)

	s.Work()

	apptest.Eventually(t, "giving the delivery up", func() bool {
		var d list[publish.Delivery]
		admin.Want(http.StatusOK, "GET", "/api/v1/webhook-deliveries?webhook_id="+w.ID, nil, &d)
		return len(d.Items) == 1 && d.Items[0].Status == "dead" && d.Items[0].LastError == "the webhook is disabled"
	})
}
