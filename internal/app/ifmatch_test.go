package app_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// The forms of the settings, users and webhooks pages save with If-Match.
func TestIfMatchSettings(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	apptest.CheckIfMatch(t, admin, "/api/v1/settings/general", func(n int) any {
		return map[string]any{"instance_name": fmt.Sprint("Home ", n), "timezone": "Europe/Vilnius"}
	})
}

func TestIfMatchUsers(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	apptest.CheckIfMatch(t, admin, "/api/v1/users/"+bob.ID, func(n int) any {
		return map[string]any{"username": "bob", "display_name": fmt.Sprint("Bob ", n), "roles": []string{"viewer"}}
	})
}

func TestIfMatchWebhooks(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	admin.Put(http.StatusOK, "/api/v1/settings/webhooks", map[string]any{"allow_http": true, "allowed_networks": []string{"127.0.0.0/8"}}, nil)
	var w struct {
		ID string `json:"id"`
	}
	hook := map[string]any{"name": "Automation", "url": "http://127.0.0.1:9/hook", "enabled": true, "event_types": []string{"user.*"}}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	apptest.CheckIfMatch(t, admin, "/api/v1/webhooks/"+w.ID, func(n int) any {
		return map[string]any{"name": fmt.Sprint("Automation ", n), "url": "http://127.0.0.1:9/hook", "enabled": true, "event_types": []string{"user.*"}}
	})
}
