package app_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// deliveryBatch is how many deliveries a cleanup removes in one transaction.
const deliveryBatch = 500

// seedDeliveries adds n deliveries that ended 30 days ago, and one of the same
// age that still waits. Two share an event.
func seedDeliveries(t *testing.T, s *apptest.Server, n int) {
	t.Helper()
	at := time.Now().AddDate(0, 0, -30).UnixMilli()
	exec(t, s, fmt.Sprintf(`INSERT INTO webhook_endpoints (id, url, description, events, secret, version, created_at, updated_at)
		SELECT 'whe_seed' || value, 'https://hooks.example.com', '', '["none"]', x'00', 1, %[1]d, %[1]d FROM json_each('[0, 1]')`, at))
	exec(t, s, `INSERT INTO webhooks (id, name, secret_hint) VALUES ('whe_seed0', 'Seed 0', '0000'), ('whe_seed1', 'Seed 1', '0000')`)
	exec(t, s, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO webhook_events SELECT printf('evt_%%026d', i), 'user.created', CAST(printf('{"n":%%.*c}', 1 + i %% 50, '1') AS BLOB), %d FROM n`, n/2, at))
	exec(t, s, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %[1]d)
		INSERT INTO webhook_deliveries (id, event_id, endpoint_id, state, attempts, next_at, created_at, finished_at)
		SELECT printf('whd_%%026d', i), printf('evt_%%026d', i / 2), 'whe_seed' || (i %% 2), CASE WHEN i = %[1]d THEN 'pending' WHEN i %% 3 = 0 THEN 'failed' ELSE 'succeeded' END,
			1, %[2]d, %[2]d, iif(i = %[1]d, 0, %[2]d + i) FROM n`, n, at))
	exec(t, s, fmt.Sprintf(`INSERT INTO webhook_attempts SELECT 'wha_' || substr(id, 5), id, %d, 5, 200, '' FROM webhook_deliveries WHERE id LIKE 'whd_0%%'`, at))
}

func sizeOfDeliveries(t *testing.T, s *apptest.Server) storage.Amount {
	t.Helper()
	count, bytes, _, err := s.Webhooks.Size(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return storage.Amount{Count: count, Bytes: bytes}
}

func cleanups(t *testing.T, s *apptest.Server) []audit.Event {
	t.Helper()
	page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup"})
	if err != nil {
		t.Fatal(err)
	}
	var out []audit.Event
	for _, r := range page.Records {
		out = append(out, r.Event)
	}
	return out
}

// The preview, the answer and the record are what the storage page loses. What
// waits stays, however old.
func TestDeliveryCleanup(t *testing.T) {
	t.Parallel()
	const n = 1_300
	s := apptest.New(t)
	admin := s.Admin()
	seedDeliveries(t, s, n)
	before := sizeOfDeliveries(t, s)
	if c := category(t, admin, "webhook_deliveries"); c.Count != n+1 || c.Bytes != before.Bytes || !c.Cleanable || time.Since(c.OldestAt) < 29*24*time.Hour {
		t.Errorf("category: %+v", c)
	}
	clean := func(days int, dry bool) (res storage.CleanupResult) {
		t.Helper()
		admin.Want(http.StatusOK, "POST", "/api/v1/storage/webhook_deliveries/cleanup", map[string]any{"older_than_days": days, "dry_run": dry}, &res)
		return res
	}
	if r := clean(60, false); r.Count != 0 {
		t.Errorf("removed %d that are not that old", r.Count)
	}
	preview := clean(7, true)
	if got := sizeOfDeliveries(t, s); got != before {
		t.Errorf("a preview removed something: %+v", got)
	}
	done := clean(7, false)
	left := sizeOfDeliveries(t, s)
	want := storage.Amount{Count: n, Bytes: before.Bytes - left.Bytes}
	if preview.Amount != want || done.Amount != want || left.Count != 1 {
		t.Errorf("preview %+v, removed %+v, want %+v; %d left", preview.Amount, done.Amount, want, left.Count)
	}
	if got := cleanupDetails(t, cleanups(t, s)[0]); got.Count != want.Count || got.Bytes != want.Bytes || got.Incomplete {
		t.Errorf("recorded %+v", got)
	}
	if d := deliveries(admin, ""); len(d) != 1 || d[0].Status != "failed" {
		t.Errorf("left: %+v", d)
	}
}

// A cleanup confirms its caller in the transaction of each batch. Once their
// access ends it removes no more and records what went before that.
func TestDeliveryCleanupNeedsCallerInEveryBatch(t *testing.T) {
	t.Parallel()
	all := endings()
	for _, name := range []string{"token revoked", "owner's role removed", "owner disabled"} {
		for _, tc := range []struct {
			name    string
			after   int // the confirmation that access ends after
			removed int64
		}{{"before the first batch", 1, 0}, {"after the first batch", 2, deliveryBatch}} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				e := all[slices.IndexFunc(all, func(e ending) bool { return e.name == name })]
				c := newCaller(t, false)
				raw := issue(t, c.client, "*", "*").Token
				seedDeliveries(t, c.s, 1_300)
				before := sizeOfDeliveries(t, c.s)

				w := cleanupCategoryAsOwner(t, c.s, raw, "webhook_deliveries", func(asked int) {
					if asked != tc.after {
						return
					}
					if err := c.s.Store.DB.Tx(t.Context(), "test.end_access", func(tx *sqlitedb.Tx) error { return e.end(t.Context(), c, tx) }); err != nil {
						t.Error(err)
					}
				})
				if w.Code != e.status || tc.removed > 0 && !strings.Contains(w.Body.String(), "500 entries were removed") {
					t.Errorf("answered %d %q", w.Code, w.Body)
				}

				left := sizeOfDeliveries(t, c.s)
				if gone := before.Count - left.Count; gone != tc.removed {
					t.Errorf("%d deliveries went, want %d", gone, tc.removed)
				}
				events := cleanups(t, c.s)
				if len(events) != 1 || events[0].Outcome != audit.OutcomeDenied || events[0].Reason != e.reason || events[0].Actor.ID != c.id {
					t.Fatalf("recorded %+v", events)
				}
				if tc.removed == 0 {
					return
				}
				if got := cleanupDetails(t, events[0]); !got.Incomplete || got.Count != tc.removed || got.Bytes != before.Bytes-left.Bytes {
					t.Errorf("recorded %+v; %d bytes went", got, before.Bytes-left.Bytes)
				}
			})
		}
	}
}

// Two cleanups at the same time each count what they removed themselves.
func TestOverlappingDeliveryCleanups(t *testing.T) {
	t.Parallel()
	const n = 1_300
	s := apptest.New(t)
	raw := issue(t, s.Admin(), "*", "*").Token
	seedDeliveries(t, s, n)
	before := sizeOfDeliveries(t, s)
	var second storage.CleanupResult
	w := cleanupCategoryAsOwner(t, s, raw, "webhook_deliveries", func(asked int) {
		if asked != 2 { // the first batch is gone
			return
		}
		var err error
		if second, err = app.Storage(s.App).Cleanup(store.System(t.Context(), "test"), "webhook_deliveries", 7, false); err != nil {
			t.Error(err)
		}
	})
	var first storage.CleanupResult
	if err := json.Unmarshal(w.Body.Bytes(), &first); w.Code != http.StatusOK || err != nil {
		t.Fatalf("answered %d %q", w.Code, w.Body)
	}
	if first.Count != deliveryBatch || second.Count != n-deliveryBatch || first.Bytes+second.Bytes != before.Bytes-sizeOfDeliveries(t, s).Bytes {
		t.Errorf("the first removed %+v, the second %+v", first.Amount, second.Amount)
	}
}

// Deliveries go when their time is over also while the module is off.
func TestDeliveryRetentionWhileOff(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	seedDeliveries(t, s, 700)
	s.Reconfigure(func(c *config.Config) { c.Features.Webhooks = false })
	s.Admin().Put(http.StatusOK, "/api/v1/settings/retention", map[string]any{"audit_days": 0, "mcp_days": 0, "deliveries_days": 7}, nil)
	if err := app.Retain(t.Context(), s.App); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM webhook_deliveries`).Scan(&left); err != nil || left != 1 {
		t.Errorf("%d deliveries left: %v", left, err)
	}
}
