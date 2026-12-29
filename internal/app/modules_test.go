package app_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// A module that is off has no routes and no permissions.
func TestDisabledModules(t *testing.T) {
	t.Parallel()
	for _, m := range []struct {
		id    string
		off   func(*config.Features)
		paths []string // GET
		perm  string   // start of its permissions
	}{
		{"users", func(f *config.Features) { f.Users = false }, []string{"/api/v1/users"}, "users:"},
		{"api_tokens", func(f *config.Features) { f.APITokens, f.MCP, f.TerraLink = false, false, false }, []string{"/api/v1/auth/tokens"}, ""},
		{"audit", func(f *config.Features) { f.Audit = false }, []string{"/api/v1/audit-events"}, "audit:"},
		{"storage", func(f *config.Features) { f.Storage = false }, []string{"/api/v1/storage"}, "storage:"},
		{"jobs", func(f *config.Features) { f.Jobs = false }, []string{"/api/v1/jobs"}, "jobs:"},
		{"mcp", func(f *config.Features) { f.MCP = false }, []string{"/api/v1/mcp-tools", "/api/v1/mcp-activity", "/api/v1/settings/mcp", "/mcp"}, "mcp:"},
		{"pulse", func(f *config.Features) { f.Pulse = false }, []string{"/api/v1/pulse/status", "/api/v1/settings/pulse"}, ""},
		{"webhooks", func(f *config.Features) { f.Webhooks = false }, []string{"/api/v1/webhooks", "/api/v1/event-types", "/api/v1/settings/webhooks"}, "webhooks:"},
		{"terralink", func(f *config.Features) { f.TerraLink = false }, []string{"/api/v1/terralink", "/.well-known/terralink"}, "terralink:"},
		{"metrics", func(f *config.Features) { f.Metrics = false }, []string{"/metrics"}, ""},
	} {
		t.Run(m.id, func(t *testing.T) {
			t.Parallel()
			s := apptest.New(t, func(c *config.Config) { m.off(&c.Features) })
			admin := s.Admin()
			for _, path := range m.paths {
				var p problem
				h := admin.Want(http.StatusNotFound, "GET", path, nil, &p)
				if p.Code != "not_found" || h.Get("Content-Type") != "application/problem+json" {
					t.Errorf("%s: %s %+v", path, h.Get("Content-Type"), p)
				}
			}
			var f struct {
				Name     string          `json:"name"`
				Version  string          `json:"version"`
				Features map[string]bool `json:"features"`
			}
			admin.Want(http.StatusOK, "GET", "/api/v1/features", nil, &f)
			if on, listed := f.Features[m.id]; on || !listed || !f.Features["storage"] && m.id != "storage" || f.Name != config.Title || f.Version != "test" {
				t.Errorf("features: %+v", f)
			}
			// What the interface's questions about accounts depend on, whatever is on.
			if kept, listed := f.Features["keeps_api_tokens"]; kept || !listed || !f.Features["stops_webhooks"] {
				t.Errorf("features about accounts: %+v", f.Features)
			}
			var a struct {
				Permissions []struct {
					ID string `json:"id"`
				} `json:"permissions"`
			}
			admin.Want(http.StatusOK, "GET", "/api/v1/access", nil, &a)
			for _, p := range a.Permissions {
				if m.perm != "" && strings.HasPrefix(p.ID, m.perm) {
					t.Errorf("the permission %s is still offered", p.ID)
				}
			}
			for path := range s.API.OpenAPI().Paths {
				if slices.Contains(m.paths, "/api/v1"+path) {
					t.Errorf("the API document still has %s", path)
				}
			}
		})
	}
}

// With every module on, all of these answer.
func TestEnabledModules(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	for _, path := range []string{"/api/v1/users", "/api/v1/auth/tokens", "/api/v1/audit-events", "/api/v1/storage", "/api/v1/jobs", "/api/v1/mcp-tools",
		"/api/v1/pulse/status", "/api/v1/webhooks", "/api/v1/event-types", "/api/v1/terralink", "/.well-known/terralink", "/metrics"} {
		admin.Want(http.StatusOK, "GET", path, nil, nil)
	}
}
