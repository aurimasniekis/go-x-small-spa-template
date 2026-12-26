package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"testing"
)

// The demo data still fits the API, and every page has something to show.
func TestDemo(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	filled := false
	err = serve(ctx, l, slog.New(slog.DiscardHandler), func(url string) {
		defer stop()
		filled = true
		for _, p := range people {
			if got := (site{"http://" + l.Addr().String(), url}).signIn(ctx, p.username).err; (got != nil) != p.disabled {
				t.Errorf("sign in as %s: %v", p.username, got)
			}
		}
		admin := site{"http://" + l.Addr().String(), url}.signIn(ctx, "admin")
		for path, atLeast := range map[string]int{
			"/users": len(people), "/webhooks": 2, "/webhook-deliveries": 1, "/auth/tokens": 2, "/auth/sessions": 1, "/mcp-activity": 3, "/audit-events": 10,
			// example:begin
			"/resources": 20,
			// example:end
		} {
			var body json.RawMessage
			admin.send(http.MethodGet, path, "", nil, &body)
			// Short lists come as they are, those with pages as items.
			var items []any
			if json.Unmarshal(body, &items) != nil {
				var page struct {
					Items []any `json:"items"`
				}
				_ = json.Unmarshal(body, &page)
				items = page.Items
			}
			if len(items) < atLeast {
				t.Errorf("%s has %d, want at least %d", path, len(items), atLeast)
			}
		}
		if admin.err != nil {
			t.Error(admin.err)
		}
	})
	if err != nil || !filled {
		t.Fatalf("filled %v: %v", filled, err)
	}
}
