package app_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
)

func jobNamed(t *testing.T, c *apptest.Client, name string) scheduler.Status {
	t.Helper()
	var jobs list[scheduler.Status]
	c.Want(http.StatusOK, "GET", "/api/v1/jobs", nil, &jobs)
	for _, j := range jobs.Items {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("no job %s in %+v", name, jobs.Items)
	return scheduler.Status{}
}

func TestJobs(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusServiceUnavailable, "POST", "/api/v1/jobs/retention/run", nil, nil) // not started yet
	s.Work()
	if j := jobNamed(t, admin, "retention"); j.Runs != 0 || j.NextRunAt.IsZero() || j.IntervalSeconds != 600 || j.Description == "" {
		t.Errorf("before the first run: %+v", j)
	}
	admin.Want(http.StatusNotFound, "POST", "/api/v1/jobs/nothing/run", nil, nil)

	// Retention removes what is too old, and only that.
	old, recent := time.Now().AddDate(0, 0, -40).UnixMilli(), time.Now().UnixMilli()
	for i, at := range []int64{old, recent} {
		if _, err := s.Store.Write().ExecContext(t.Context(), `INSERT INTO mcp_calls (id, at, user_id, username, token_id, tool, outcome, status, duration_ms)
			VALUES (?, ?, '', '', '', 'x', 'ok', 200, 1)`, i, at); err != nil {
			t.Fatal(err)
		}
	}
	admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/retention/run", nil, nil)
	apptest.Eventually(t, "the run", func() bool { return jobNamed(t, admin, "retention").Runs == 1 })
	if j := jobNamed(t, admin, "retention"); j.Running || j.LastError != "" || j.LastRunAt.IsZero() {
		t.Errorf("after the run: %+v", j)
	}
	var calls list[struct{ ID string }]
	admin.Want(http.StatusOK, "GET", "/api/v1/mcp-activity", nil, &calls)
	if len(calls.Items) != 1 || calls.Items[0].ID != "1" {
		t.Errorf("after retention: %+v", calls.Items)
	}
	admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/housekeeping/run", nil, nil)
	apptest.Eventually(t, "housekeeping", func() bool { return jobNamed(t, admin, "housekeeping").Runs == 1 })
	if j := jobNamed(t, admin, "housekeeping"); j.Failures != 0 {
		t.Errorf("housekeeping: %+v", j)
	}
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=job.run", nil, &log)
	if len(log.Items) != 2 {
		t.Errorf("audited job runs: %+v", log.Items)
	}
}

func category(t *testing.T, c *apptest.Client, id string) storage.CategoryUsage {
	t.Helper()
	var r storage.Report
	c.Want(http.StatusOK, "GET", "/api/v1/storage", nil, &r)
	if r.Database.SizeBytes == 0 || r.Disk.TotalBytes == 0 || r.CheckedAt.IsZero() {
		t.Errorf("report: %+v", r)
	}
	for _, c := range r.Categories {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no category %s in %+v", id, r.Categories)
	return storage.CategoryUsage{}
}

func TestStorage(t *testing.T) {
	var dir string
	s := apptest.New(t, func(c *config.Config) { dir = c.BackupDir() })
	admin := s.Admin()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, days := range []int{30, 20, 1} {
		f := filepath.Join(dir, string(rune('a'+i))+".db")
		if err := os.WriteFile(f, make([]byte, 100), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().AddDate(0, 0, -days)
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if c := category(t, admin, "backups"); c.Count != 3 || c.Bytes != 300 || !c.Cleanable {
		t.Errorf("backups: %+v", c)
	}
	clean := func(id string, days int, dry bool) (res storage.CleanupResult) {
		t.Helper()
		admin.Want(http.StatusOK, "POST", "/api/v1/storage/"+id+"/cleanup", map[string]any{"older_than_days": days, "dry_run": dry}, &res)
		return res
	}
	if r := clean("backups", 7, true); r.Count != 2 || r.Bytes != 200 || !r.DryRun {
		t.Errorf("preview: %+v", r)
	}
	if c := category(t, admin, "backups"); c.Count != 3 {
		t.Errorf("a preview removed something: %+v", c)
	}
	if r := clean("backups", 7, false); r.Count != 2 || r.DryRun {
		t.Errorf("cleanup: %+v", r)
	}
	if r := clean("backups", 0, false); r.Count != 0 {
		t.Errorf("the newest backup went: %+v", r)
	}

	// The audit log verifies after its oldest part is gone.
	before := category(t, admin, "audit")
	if before.Count == 0 || before.OldestAt.IsZero() || time.Since(before.OldestAt) > time.Hour {
		t.Errorf("audit: %+v", before)
	}
	time.Sleep(5 * time.Millisecond)
	var head list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events", nil, &head)
	if len(head.Items) == 0 {
		t.Fatal("no audit events")
	}
	newest := head.Items[0].Seq // the list is newest first
	var newestBytes int64
	if err := s.Store.Read().QueryRowContext(t.Context(), "SELECT "+app.AuditBytes()+" FROM audit_events WHERE seq = ?", newest).Scan(&newestBytes); err != nil {
		t.Fatal(err)
	}
	preview := clean("audit", 0, true)
	done := clean("audit", 0, false)
	// Everything older than now goes, except the newest event. The preview and
	// the category are measured alike, so the rest is exactly the newest event.
	if preview.Count != before.Count-1 || preview.Bytes <= 0 || preview.Bytes > before.Bytes {
		t.Errorf("preview %+v, category %+v", preview, before)
	}
	if got := before.Bytes - preview.Bytes; got != newestBytes {
		t.Errorf("total minus preview is %d bytes, the newest event is %d", got, newestBytes)
	}
	if done.Count != preview.Count || done.Bytes != preview.Bytes || done.Count == 0 || done.Bytes == 0 {
		t.Errorf("audit cleanup: %+v, preview %+v", done, preview)
	}
	// The newest event is never deleted. The cleanup adds events of its own (the
	// audit.pruned record and the request), so the count may not fall by exactly
	// done.Count; the newest event from before must still be on the first page.
	var kept list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events", nil, &kept)
	found := false
	for _, e := range kept.Items {
		found = found || e.Seq == newest
	}
	if !found {
		t.Errorf("the newest event %d is gone after the cleanup", newest)
	}
	if after := category(t, admin, "audit"); after.Count == 0 || after.Count >= before.Count {
		t.Errorf("audit after cleanup: %+v; before %+v, removed %d", after, before, done.Count)
	}
	var ok struct{ OK bool }
	if admin.Want(http.StatusOK, "POST", "/api/v1/audit-events/verify", nil, &ok); !ok.OK {
		t.Error("the audit log does not verify after a cleanup")
	}
	admin.Want(http.StatusNotFound, "POST", "/api/v1/storage/nothing/cleanup", map[string]any{"older_than_days": 1, "dry_run": true}, nil)
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/storage/audit/cleanup", map[string]any{"older_than_days": 1}, nil)
}

func TestMetricsAndManagement(t *testing.T) {
	s := apptest.New(t)
	s.Work()
	admin := s.Admin()
	admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/housekeeping/run", nil, nil)
	apptest.Eventually(t, "housekeeping", func() bool { return jobNamed(t, admin, "housekeeping").Runs == 1 })
	res := admin.Do(t.Context(), "GET", "/metrics", nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	for _, want := range []string{`_job_runs_total{job="housekeeping",result="`, `_pulse_outbox_pending 0`, `version="test"`, `_http_request`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in /metrics", want)
		}
	}
	for path, want := range map[string]int{"/metrics": http.StatusOK, "/healthz": http.StatusOK, "/readyz": http.StatusServiceUnavailable, "/api/v1/version": http.StatusNotFound} {
		rec := httptest.NewRecorder()
		s.ManagementHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("management %s: %d, want %d", path, rec.Code, want)
		}
	}
}
