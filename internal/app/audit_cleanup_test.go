package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// A cleanup of the audit log goes in batches. One that stops between them
// records the count and the size of what went, not of all that was due.
func TestInterruptedAuditCleanupRecordsWhatWent(t *testing.T) {
	t.Parallel()
	// Enough for three batches of the chain's 5,000.
	const events = 12_000
	for _, tc := range []struct {
		name   string
		hangUp bool
	}{{"a batch fails", false}, {"the client hangs up", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := apptest.New(t)
			key := issue(t, s.Admin(), "*", "*").Token
			seedAudit(t, s, events)
			sizes := auditSizes(t, s)

			ctx, hangUp := context.WithCancel(t.Context())
			defer hangUp()
			if tc.hangUp {
				go func() {
					// Once the first batch is gone.
					for ctx.Err() == nil {
						var first int64
						if s.Store.Read().QueryRowContext(ctx, "SELECT min(seq) FROM audit_events").Scan(&first) == nil && first > 1 {
							hangUp()
							return
						}
						time.Sleep(time.Millisecond)
					}
				}()
			} else {
				_, err := s.Store.Write().ExecContext(t.Context(),
					"CREATE TRIGGER stop BEFORE DELETE ON audit_events WHEN old.seq > 7000 BEGIN SELECT RAISE(ABORT, 'stop'); END")
				if err != nil {
					t.Fatal(err)
				}
			}
			// Not admin.Do: it fails the test when the client gives up.
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/api/v1/storage/audit/cleanup",
				strings.NewReader(`{"older_than_days": 7, "dry_run": false}`))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+key)
			if res, err := http.DefaultClient.Do(r); err == nil {
				_ = res.Body.Close()
			}

			var page auditchain.Page
			apptest.Eventually(t, "the record of the cleanup", func() bool {
				var err error
				page, err = s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup"})
				return err == nil && len(page.Records) > 0
			})
			if len(page.Records) != 1 {
				t.Fatalf("%d records", len(page.Records))
			}
			got := cleanupDetails(t, page.Records[0].Event)
			kept := auditSizes(t, s)
			var count, bytes int64
			for seq, size := range sizes {
				if _, ok := kept[seq]; !ok {
					count++
					bytes += size
				}
			}
			if count == 0 || count >= events {
				t.Fatalf("the cleanup was not interrupted: %d events went", count)
			}
			if !got.Incomplete || got.Count != count || got.Bytes != bytes {
				t.Errorf("recorded %+v; %d events of %d bytes went", got, count, bytes)
			}
			verifyAudit(t, s)
		})
	}
}

// A cleanup confirms its caller before each batch. Once their access ends it
// removes no more, says so, and records what went before that.
func TestAuditCleanupNeedsCallerInEveryBatch(t *testing.T) {
	t.Parallel()
	// Each cleanup below removes one batch of the chain's 5,000 and is then
	// refused. There is enough left for the last one to have a second batch.
	const events, batch = 16_000, 5_000
	s := apptest.New(t)
	admin := s.Admin()
	seedAudit(t, s, events)

	all := endings()
	for i, tc := range []struct {
		ending string
		// days is how old an entry has to be to go. With 0 also the newest
		// one of the start is due, once the cleanup has added its own.
		days int
	}{{"sessions ended", 7}, {"token revoked", 7}, {"role removed", 0}} {
		t.Run(tc.ending, func(t *testing.T) {
			e := all[slices.IndexFunc(all, func(e ending) bool { return e.name == tc.ending })]
			var u user
			name := fmt.Sprintf("carol%d", i)
			admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(name, "admin"), &u)
			client := s.SignIn(name, apptest.AdminPassword)
			if e.token {
				client = s.WithToken(issue(t, client, "*", "*").Token)
				client.Want(http.StatusOK, "GET", "/api/v1/users", nil, nil) // its first use writes
			}
			// The access ends in the transaction of the first batch.
			end := map[string]string{
				"sessions ended": "DELETE FROM auth_sessions WHERE user_id = '" + u.ID + "'",
				"token revoked":  "UPDATE auth_api_tokens SET revoked_at = 1 WHERE owner_id = '" + u.ID + "'",
				"role removed":   "UPDATE user_roles SET role = 'viewer' WHERE user_id = '" + u.ID + "'",
			}[e.name]
			for _, on := range []string{"INSERT", "UPDATE"} {
				exec(t, s, "CREATE TRIGGER end_"+on+" AFTER "+on+" ON audit_prune BEGIN "+end+"; END")
				defer exec(t, s, "DROP TRIGGER end_"+on)
			}
			sizes := auditSizes(t, s)

			res := client.Do(t.Context(), http.MethodPost, "/api/v1/storage/audit/cleanup",
				map[string]any{"older_than_days": tc.days, "dry_run": false}, nil)
			defer func() { _ = res.Body.Close() }()
			var p struct{ Detail string }
			if err := json.NewDecoder(res.Body).Decode(&p); err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != e.status || !strings.Contains(p.Detail, "5000 entries were removed") {
				t.Errorf("answered %d %q", res.StatusCode, p.Detail)
			}

			kept := auditSizes(t, s)
			var count, bytes int64
			for seq, size := range sizes {
				if _, ok := kept[seq]; !ok {
					count++
					bytes += size
				}
			}
			if count != batch {
				t.Errorf("%d events went, want one batch", count)
			}
			page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup"})
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Records) != i+1 {
				t.Fatalf("%d records, want %d", len(page.Records), i+1)
			}
			ev := page.Records[0].Event // the newest first
			got := cleanupDetails(t, ev)
			if ev.Outcome != audit.OutcomeDenied || ev.Reason != e.reason || ev.Actor.ID != u.ID {
				t.Errorf("recorded %q %q by %q", ev.Outcome, ev.Reason, ev.Actor.ID)
			}
			if !got.Incomplete || got.Count != count || got.Bytes != bytes {
				t.Errorf("recorded %+v; %d events of %d bytes went", got, count, bytes)
			}
			verifyAudit(t, s)
		})
	}

	// The server's own cleanup has no caller to confirm.
	res, err := app.Storage(s.App).Cleanup(store.System(t.Context(), "test"), "audit", 0, false)
	if err != nil || res.Count == 0 {
		t.Errorf("removed %+v: %v", res, err)
	}
	verifyAudit(t, s)
}

// A cleanup states what it removed itself, also when another one removes the
// rest of what was due while it runs.
func TestOverlappingAuditCleanupsRecordTheirOwn(t *testing.T) {
	t.Parallel()
	// One batch of the chain's 5,000 for the first, the rest for the second.
	const events, batch = 6_000, 5_000
	s := apptest.New(t)
	raw := issue(t, s.Admin(), "*", "*").Token
	seedAudit(t, s, events)
	sizes := auditSizes(t, s)

	var second storage.CleanupResult
	w := cleanupAsOwner(t, s, raw, func(asked int) {
		if asked != 2 { // the first batch is gone
			return
		}
		var err error
		second, err = app.Storage(s.App).Cleanup(store.System(t.Context(), "test"), "audit", 7, false)
		if err != nil {
			t.Error(err)
		}
	})
	var first storage.CleanupResult
	if err := json.Unmarshal(w.Body.Bytes(), &first); w.Code != http.StatusOK || err != nil {
		t.Fatalf("answered %d %q", w.Code, w.Body)
	}

	kept := auditSizes(t, s)
	var gone []int64
	for seq := range sizes {
		if _, ok := kept[seq]; !ok {
			gone = append(gone, seq)
		}
	}
	slices.Sort(gone)
	if len(gone) <= batch {
		t.Fatalf("%d events went", len(gone))
	}
	want := []storage.Amount{{Count: batch}, {Count: int64(len(gone) - batch)}}
	for i, seq := range gone {
		want[min(i/batch, 1)].Bytes += sizes[seq]
	}
	page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "storage.cleanup", Oldest: true})
	if err != nil || len(page.Records) != 2 {
		t.Fatalf("%d records: %v", len(page.Records), err)
	}
	// The second one finished, and was recorded, first.
	for i, c := range []struct {
		name   string
		answer storage.Amount
		record int
	}{{"first", first.Amount, 1}, {"second", second.Amount, 0}} {
		got := cleanupDetails(t, page.Records[c.record].Event)
		if c.answer != want[i] || got.Count != want[i].Count || got.Bytes != want[i].Bytes || got.Incomplete {
			t.Errorf("the %s cleanup answered %+v and recorded %+v, want %+v", c.name, c.answer, got, want[i])
		}
	}
	verifyAudit(t, s)
}

// Access can end after the cleanup was let through and before its first batch.
// Nothing goes then, and the refusal is recorded once.
func TestAuditCleanupRefusedBeforeFirstBatch(t *testing.T) {
	t.Parallel()
	all := endings()
	for _, name := range []string{"token revoked", "owner's role removed"} {
		t.Run(name, func(t *testing.T) {
			e := all[slices.IndexFunc(all, func(e ending) bool { return e.name == name })]
			c := newCaller(t, false)
			raw := issue(t, c.client, "*", "*").Token
			seedAudit(t, c.s, 1_000)
			sizes := auditSizes(t, c.s)

			w := cleanupAsOwner(t, c.s, raw, func(asked int) {
				if asked != 1 {
					t.Errorf("confirmed %d times", asked)
					return
				}
				err := c.s.Store.DB.Tx(t.Context(), "test.end_access", func(tx *sqlitedb.Tx) error {
					return e.end(t.Context(), c, tx)
				})
				if err != nil {
					t.Error(err)
				}
			})
			if w.Code != e.status {
				t.Errorf("answered %d %q, want %d", w.Code, w.Body, e.status)
			}

			kept := auditSizes(t, c.s)
			for seq := range sizes {
				if _, ok := kept[seq]; !ok {
					t.Fatalf("event %d is gone", seq)
				}
			}
			page, err := c.s.Store.Chain.List(t.Context(), auditchain.ListOptions{Outcome: audit.OutcomeDenied})
			if err != nil || len(page.Records) != 1 {
				t.Fatalf("%d denied entries: %v", len(page.Records), err)
			}
			if ev := page.Records[0].Event; ev.Action != "storage.cleanup" || ev.Reason != e.reason || ev.Actor.ID != c.id {
				t.Errorf("recorded %q %q by %q", ev.Action, ev.Reason, ev.Actor.ID)
			}
			verifyAudit(t, c.s)
		})
	}
}

// cleanupAsOwner cleans up the audit log as a request with the token raw would,
// and answers as the server does. after runs once each transaction that
// confirmed the caller has committed, counted from 1: the first confirmation,
// then each batch. So a test can act between two of them.
func cleanupAsOwner(t *testing.T, s *apptest.Server, raw string, after func(asked int)) *httptest.ResponseRecorder {
	t.Helper()
	return cleanupCategoryAsOwner(t, s, raw, "audit", after)
}

func cleanupCategoryAsOwner(t *testing.T, s *apptest.Server, raw, category string, after func(asked int)) *httptest.ResponseRecorder {
	t.Helper()
	h := app.Authenticate(s.App)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := store.Require(r.Context(), identity.StorageManage)
		check, err := s.Store.Confirmation(ctx, "storage.cleanup")
		if err != nil {
			t.Error(err)
			return
		}
		asked := 0
		ctx = store.WithConfirm(ctx, func(ctx context.Context, tx *sqlitedb.Tx, _ []rbac.Permission) error {
			if err := check(ctx, tx); err != nil {
				return err
			}
			asked++
			n := asked
			tx.AfterCommit(func() { after(n) })
			return nil
		})
		res, err := app.Storage(s.App).Cleanup(ctx, category, 7, false)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// seedAudit adds events that are 30 days old.
func seedAudit(t *testing.T, s *apptest.Server, events int) {
	t.Helper()
	at := time.Now().AddDate(0, 0, -30)
	for range events / 1000 {
		err := s.Store.DB.Tx(t.Context(), "test.seed", func(tx *sqlitedb.Tx) error {
			for range 1000 {
				if _, err := s.Store.Chain.Append(t.Context(), tx, audit.Event{Action: "test.old", Outcome: audit.OutcomeSuccess,
					Time: at, Actor: audit.Actor{Kind: audit.KindSystem, ID: "test"}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

type cleanupEntry struct {
	Count, Bytes int64
	Incomplete   bool
}

func cleanupDetails(t *testing.T, ev audit.Event) (out cleanupEntry) {
	t.Helper()
	raw, err := json.Marshal(ev.Details)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func exec(t *testing.T, s *apptest.Server, query string) {
	t.Helper()
	if _, err := s.Store.Write().ExecContext(context.WithoutCancel(t.Context()), query); err != nil {
		t.Fatal(err)
	}
}

func verifyAudit(t *testing.T, s *apptest.Server) {
	t.Helper()
	if res, err := s.Store.Chain.Verify(t.Context()); err != nil || !res.OK {
		t.Errorf("the audit log does not verify: %+v %v", res, err)
	}
}

// auditSizeSQL is an SQL expression for the size of an event, the sum over
// every column the table has, to check the chain's numbers against.
func auditSizeSQL(t *testing.T, s *apptest.Server) (out string) {
	t.Helper()
	err := s.Store.Read().QueryRowContext(t.Context(),
		"SELECT 'octet_length(' || group_concat(name, ') + octet_length(') || ')' FROM pragma_table_info('audit_events')").Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// auditSizes is the size of every event, by its number.
func auditSizes(t *testing.T, s *apptest.Server) map[int64]int64 {
	t.Helper()
	rows, err := s.Store.Read().QueryContext(t.Context(), "SELECT seq, "+auditSizeSQL(t, s)+" FROM audit_events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]int64{}
	for rows.Next() {
		var seq, size int64
		if err := rows.Scan(&seq, &size); err != nil {
			t.Fatal(err)
		}
		out[seq] = size
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
