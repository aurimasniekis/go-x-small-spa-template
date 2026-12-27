package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// A cleanup of the audit log goes in batches. One that stops between them
// records the count and the size of what went, not of all that was due.
func TestInterruptedAuditCleanupRecordsWhatWent(t *testing.T) {
	// Enough for several batches of the chain's 5,000.
	const events = 30_000
	for _, tc := range []struct {
		name   string
		hangUp bool
	}{{"a batch fails", false}, {"the client hangs up", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := apptest.New(t)
			key := issue(t, s.Admin(), "*", "*").Token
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
			var got struct {
				Count, Bytes int64
				Incomplete   bool
			}
			raw, err := json.Marshal(page.Records[0].Event.Details)
			if err == nil {
				err = json.Unmarshal(raw, &got)
			}
			if err != nil {
				t.Fatal(err)
			}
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
		})
	}
}

// auditSizes is the size of every event, by its number.
func auditSizes(t *testing.T, s *apptest.Server) map[int64]int64 {
	t.Helper()
	rows, err := s.Store.Read().QueryContext(t.Context(), "SELECT seq, "+app.AuditBytes()+" FROM audit_events")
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
