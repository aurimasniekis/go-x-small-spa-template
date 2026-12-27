package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

func allowLoopback(admin *apptest.Client, allowed bool) {
	networks := []string{}
	if allowed {
		networks = []string{"127.0.0.0/8"}
	}
	admin.Put(http.StatusOK, "/api/v1/settings/webhooks", map[string]any{"allow_http": true, "allowed_networks": networks}, nil)
}

func TestWebhookFilters(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	hook := func(name string, filters ...string) map[string]any {
		return map[string]any{"name": name, "url": "https://hooks.example.com/a", "enabled": true, "event_types": filters}
	}
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook("Allowed", "user.created", "user.*", "*"), &w)

	refused := func(method, path, filter, message string, header ...http.Header) {
		t.Helper()
		var p problem
		admin.Want(http.StatusUnprocessableEntity, method, path, hook("Refused", "user.*", filter), &p, header...)
		if len(p.Errors) != 1 || p.Errors[0].Field != "event_types" || !strings.Contains(p.Errors[0].Message, message) {
			t.Errorf("%s with %q: %+v", method, filter, p)
		}
	}
	etag := http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", "/api/v1/webhooks/"+w.ID, nil, nil).Get("ETag")}}
	const allowed = "use an event name such as user.created, the start of names followed by .* such as user.*, or * for every event"
	for _, f := range []string{"*.created", "user*", "user.c*", "user.?reated", "[u]ser.created", "*.*", ".*", ""} {
		refused("POST", "/api/v1/webhooks", f, allowed)
		refused("PUT", "/api/v1/webhooks/"+w.ID, f, allowed, etag)
	}
	// A filter of an allowed form must still match something.
	refused("POST", "/api/v1/webhooks", "invoice.*", "matches no event")
	refused("POST", "/api/v1/webhooks", "user.renamed", "matches no event")

	// Terraform is refused with the same words, on the same attribute. Its
	// protocol has 400 for every invalid argument.
	token := s.WithToken(admin.Token("terralink:manage", "webhooks:read", "webhooks:manage"))
	planned := map[string]any{"name": "Terraform", "url": "https://hooks.example.com/a", "enabled": true, "event_types": []string{"*.created"}}
	res := token.Do(t.Context(), "POST", "/terralink/v1/links/"+s.Link().ID()+"/resources/webhook/create",
		map[string]any{"protocol": "1", "contract": s.Link().Contract(), "config": planned, "planned": planned}, nil)
	body, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), allowed) || !strings.Contains(string(body), `"path":"/event_types"`) {
		t.Errorf("Terraform: %d %s (%v)", res.StatusCode, body, err)
	}

	var all list[publish.Webhook]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, &all)
	if len(all.Items) != 1 || all.Items[0].Version != w.Version || !slices.Equal(all.Items[0].EventTypes, []string{"user.created", "user.*", "*"}) {
		t.Errorf("after the refusals: %+v", all.Items)
	}
}

// A filter saved before only some forms were allowed is matched as before. A
// change may keep or remove it, but not add one.
func TestStoredWebhookFilter(t *testing.T) {
	got := make(chan received, 10)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- received{r.Header, b}
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	hook := map[string]any{"name": "Old", "url": target.URL, "enabled": true, "event_types": []string{"user.*"}}
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	if err := s.Store.DB.Tx(t.Context(), "seed", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE webhooks SET event_types = '["*.created","*.deleted"]' WHERE id = ?`, w.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	var u struct {
		ID string `json:"id"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), &u)
	admin.Put(http.StatusOK, "/api/v1/users/"+u.ID, map[string]any{"username": "nora", "display_name": "Nora", "roles": []string{"viewer"}}, nil)
	if err := s.Webhooks.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	var e publish.Envelope
	if len(got) != 1 {
		t.Fatalf("%d requests arrived, want the one for user.created", len(got))
	}
	if err := json.Unmarshal((<-got).body, &e); err != nil || e.Type != publish.TypeOf("user.created") {
		t.Errorf("sent %+v (%v)", e, err)
	}

	path := "/api/v1/webhooks/" + w.ID
	// The stored filters, in any order, do not stand in the way of a change.
	hook["name"], hook["enabled"], hook["event_types"] = "Renamed", false, []string{"*.deleted", "*.created"}
	admin.Put(http.StatusOK, path, hook, &w)
	if w.Name != "Renamed" || w.Enabled || !slices.Equal(w.EventTypes, []string{"*.deleted", "*.created"}) {
		t.Errorf("turned off and renamed: %+v", w)
	}
	// Terraform keeps them too.
	token := s.WithToken(admin.Token("terralink:manage", "webhooks:read", "webhooks:manage"))
	terraform := func(filters ...string) (int, string) {
		t.Helper()
		state := func(name string, filters []string) map[string]any {
			return map[string]any{"id": w.ID, "name": name, "url": target.URL, "enabled": false, "event_types": filters}
		}
		res := token.Do(t.Context(), "POST", "/terralink/v1/links/"+s.Link().ID()+"/resources/webhook/update",
			map[string]any{"protocol": "1", "contract": s.Link().Contract(), "prior": state(w.Name, w.EventTypes),
				"config": state("Terraform", filters), "planned": state("Terraform", filters)}, nil)
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(b)
	}
	if status, body := terraform("*.created", "*.deleted"); status != http.StatusOK {
		t.Errorf("Terraform keeping the filters: %d %s", status, body)
	}

	// One old filter goes, the other stays.
	hook["event_types"] = []string{"*.created"}
	admin.Put(http.StatusOK, path, hook, &w)
	// The removed one, or any other, cannot be added again.
	for _, added := range []string{"*.deleted", "*.updated"} {
		hook["event_types"] = []string{"*.created", added}
		admin.Put(http.StatusUnprocessableEntity, path, hook, nil)
		if status, body := terraform("*.created", added); status != http.StatusBadRequest || !strings.Contains(body, "is not allowed") {
			t.Errorf("Terraform adding %s: %d %s", added, status, body)
		}
	}
	// Nor copied to a new webhook.
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/webhooks", map[string]any{"name": "Copy", "url": target.URL,
		"enabled": true, "event_types": []string{"*.created"}}, nil)
}

func TestWebhookTimeoutAndAttempts(t *testing.T) {
	release := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer target.Close()
	defer close(release)
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)

	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "Defaults", "url": target.URL, "enabled": true, "event_types": []string{}}, &w)
	if w.TimeoutSeconds != 10 || w.MaxAttempts != 8 {
		t.Errorf("defaults: %d s, %d attempts", w.TimeoutSeconds, w.MaxAttempts)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "Impatient", "url": target.URL, "enabled": true,
		"event_types": []string{}, "timeout_seconds": 1, "max_attempts": 2}, &w)

	var d publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d)
	// Its own second, not the default ten.
	if d.Status != "failed" || d.Attempts != 1 || d.ResponseStatus != 0 || d.DurationMS < 900 || d.DurationMS >= 9000 || d.LastError == "" {
		t.Fatalf("first attempt: %+v", d)
	}
	if err := s.Store.DB.Tx(t.Context(), "make_due", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE webhook_deliveries SET next_attempt_at = 0 WHERE id = ?`, d.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Webhooks.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := deliveries(admin, "webhook_id="+w.ID); len(got) != 1 || got[0].Status != "dead" || got[0].Attempts != 2 {
		t.Errorf("after the last of its attempts: %+v", got)
	}
}

// The network settings count when a delivery is sent, not when it was queued.
func TestForbiddenAddressOfWaitingDelivery(t *testing.T) {
	got := make(chan struct{}, 10)
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got <- struct{}{} }))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "Forbidden later", "url": target.URL, "enabled": true,
		"event_types": []string{"user.*"}}, &w)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	allowLoopback(admin, false)

	start := time.Now()
	if err := s.Webhooks.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := deliveries(admin, "webhook_id="+w.ID)
	if len(d) != 1 || d[0].Status != "failed" || d[0].Attempts != 1 || d[0].ResponseStatus != 0 || d[0].LastError == "" || d[0].NextAttemptAt.Before(start) {
		t.Errorf("delivery: %+v", d)
	}
	if len(got) != 0 {
		t.Error("the forbidden address was called")
	}
}

// The limits of a new or changed webhook. What it already has is kept.
func TestWebhookLimits(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	hook := func(url string, filters []string) map[string]any {
		return map[string]any{"name": "Limits", "url": url, "enabled": true, "event_types": filters}
	}
	const base = "https://hooks.example.com/"
	long := base + strings.Repeat("é", 1100) // under 2000 characters, over 2048 bytes
	many := slices.Repeat([]string{"user.created"}, 100)
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook(base, many), &w)
	path := "/api/v1/webhooks/" + w.ID
	etag := http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")}}

	refused := func(body map[string]any, field, message string) {
		t.Helper()
		for method, to := range map[string]string{"POST": "/api/v1/webhooks", "PUT": path} {
			var p problem
			admin.Want(http.StatusUnprocessableEntity, method, to, body, &p, etag)
			if len(p.Errors) != 1 || !strings.HasSuffix(p.Errors[0].Field, field) || !strings.Contains(p.Errors[0].Message, message) {
				t.Errorf("%s %s: %+v", method, field, p)
			}
		}
	}
	refused(hook(base, append(many, "user.created")), "event_types", "100")
	refused(hook(base, []string{strings.Repeat("a", 256)}), "event_types", "at most 255")
	refused(hook(base, []string{strings.Repeat("a", 256) + ".*"}), "event_types", "at most 255")
	refused(hook(base+"a#part", many), "url", "fragment")
	refused(hook(long, many), "url", "at most 2048 bytes")

	// Terraform has no schema rule for the number: the server's words reach it.
	token := s.WithToken(admin.Token("terralink:manage", "webhooks:read", "webhooks:manage"))
	planned := hook(base, append(many, "user.updated"))
	res := token.Do(t.Context(), "POST", "/terralink/v1/links/"+s.Link().ID()+"/resources/webhook/create",
		map[string]any{"protocol": "1", "contract": s.Link().Contract(), "config": planned, "planned": planned}, nil)
	body, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "use at most 100") {
		t.Errorf("Terraform: %d %s (%v)", res.StatusCode, body, err)
	}

	// Saved before these rules: kept as long as it is not changed.
	old := strings.Repeat("a", 256)
	for _, url := range []string{base + "a#part", long} {
		if err := s.Store.DB.Tx(t.Context(), "seed", func(tx *sqlitedb.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE webhooks SET url = ?, event_types = ? WHERE id = ?`, url, `["`+old+`"]`, w.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		admin.Put(http.StatusOK, path, hook(url, []string{old}), nil)
		admin.Put(http.StatusUnprocessableEntity, path, hook(url+"x", []string{old}), nil)
	}
}

// The pause before the next attempt doubles.
func TestWebhookPauseGrows(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	var w publish.Webhook
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": "Failing", "url": target.URL, "enabled": true,
		"event_types": []string{"user.*"}}, &w)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)

	for i, pause := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute} {
		start := time.Now()
		// An hour on, each of these pauses is over.
		if err := s.Webhooks.RoundAt(t.Context(), start.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		d := deliveries(admin, "webhook_id="+w.ID)
		if len(d) != 1 || d[0].Attempts != i+1 {
			t.Fatalf("attempt %d: %+v", i+1, d)
		}
		// The store keeps milliseconds.
		if got := d[0].NextAttemptAt.Sub(start); got < pause-time.Second || got > pause+20*time.Second {
			t.Errorf("after attempt %d the next is in %v, want %v", i+1, got, pause)
		}
	}
}

// What a delivery leaves behind: the webhook's state, the change feed, and an
// error that does not show the URL.
func TestWebhookAfterDelivery(t *testing.T) {
	var fail atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer target.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	hook := func(name, url string) (w publish.Webhook) {
		t.Helper()
		admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": name, "url": url, "enabled": true,
			"event_types": []string{}}, &w)
		return w
	}
	w := hook("Target", target.URL)
	test := func(id string) (d publish.Delivery) {
		t.Helper()
		admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+id+"/test", nil, &d)
		return d
	}
	for _, want := range []string{"ok", "failing"} {
		fail.Store(want == "failing")
		start := time.Now().Add(-time.Second)
		test(w.ID)
		var got publish.Webhook
		admin.Want(http.StatusOK, "GET", "/api/v1/webhooks/"+w.ID, nil, &got)
		if got.LastStatus != want || got.LastDeliveryAt.Before(start) || got.Version != w.Version {
			t.Errorf("after a delivery: %+v", got)
		}
	}

	// The delivery of a queued event tells open streams about the webhook.
	fail.Store(false)
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res := admin.Do(ctx, "GET", "/api/v1/changes?live=1", nil, nil)
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	wait := func(parts ...string) {
		t.Helper()
		for lines.Scan() {
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(lines.Text(), p) }) {
				return
			}
		}
		t.Fatalf("the stream did not say %q: %v", parts, lines.Err())
	}
	wait("event: position")
	if err := s.Webhooks.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	wait("data: ", `"webhook"`, w.ID)

	unreachable := hook("Unreachable", closed.URL+"/private-path?key=hidden")
	d := test(unreachable.ID)
	if d.Status != "failed" || d.LastError == "" || strings.Contains(d.LastError, "hidden") || strings.Contains(d.LastError, "private-path") {
		t.Errorf("an unreachable receiver: %+v", d)
	}
}

// A receiver that has not answered yet does not hold up the others.
func TestSlowReceiverDelaysNobody(t *testing.T) {
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	// Each of the two answers only after both requests have arrived.
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	first, second := httptest.NewServer(handler), httptest.NewServer(handler)
	defer first.Close()
	defer second.Close()
	s := apptest.New(t)
	admin := s.Admin()
	allowLoopback(admin, true)
	for name, url := range map[string]string{"First": first.URL, "Second": second.URL} {
		admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", map[string]any{"name": name, "url": url, "enabled": true,
			"event_types": []string{"user.*"}, "timeout_seconds": 60}, nil)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("nora", "viewer"), nil)

	done := make(chan error, 1)
	go func() { done <- s.Webhooks.Round(t.Context()) }()
	for i := range 2 {
		select {
		case <-arrived:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatalf("only %d of the 2 receivers were called while neither had answered", i)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
