package app_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

func withJobs(t *testing.T, list ...scheduler.Job) *apptest.Server {
	t.Helper()
	s := apptest.New(t)
	if err := app.SetJobs(s.App, list...); err != nil {
		t.Fatal(err)
	}
	return s
}

// A job runs once at a time. What a run started by hand writes is recorded as
// the job, and the person in job.run; its schedule starts over.
func TestJobStartedByHand(t *testing.T) {
	t.Parallel()
	var s *apptest.Server
	release := make(chan struct{})
	s = withJobs(t, scheduler.Job{Name: "slow", Every: time.Hour, Run: func(ctx context.Context) error {
		<-release
		return s.Store.Tx(ctx, "test.job", func(tx *sqlitedb.Tx) error {
			return s.Store.Record(ctx, tx, store.Change{Kind: "test", Action: "job", ID: "1"})
		})
	}})
	admin := s.Admin()
	s.Work()
	before := jobNamed(t, admin, "slow").NextRunAt
	time.Sleep(20 * time.Millisecond)

	var started scheduler.Status
	admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/slow/run", nil, &started)
	if !started.Running || started.LastRunAt.IsZero() || !started.NextRunAt.IsZero() {
		t.Errorf("answer to the start: %+v", started)
	}
	// A running job is refused while another write holds the database.
	if err := s.Store.DB.Tx(t.Context(), "test.hold", func(*sqlitedb.Tx) error {
		admin.Want(http.StatusConflict, "POST", "/api/v1/jobs/slow/run", nil, nil)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	apptest.Eventually(t, "the run", func() bool { return jobNamed(t, admin, "slow").Runs == 1 })
	apptest.Eventually(t, "the next run", func() bool { return jobNamed(t, admin, "slow").NextRunAt.After(before) })
	if j := jobNamed(t, admin, "slow"); j.LastError != "" || j.Failures != 0 {
		t.Errorf("after the run: %+v", j)
	}

	for action, actor := range map[string]string{"job.run": apptest.AdminName, "test.job": "slow"} {
		var log list[auditEvent]
		admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action="+action, nil, &log)
		if len(log.Items) != 1 || log.Items[0].Actor.Name != actor {
			t.Errorf("%s: %+v, want one by %s", action, log.Items, actor)
		}
	}
}

// A panic is a failed run, in the status and the metrics, and the job keeps
// its schedule.
func TestJobPanics(t *testing.T) {
	t.Parallel()
	s := withJobs(t, scheduler.Job{Name: "boom", Every: 20 * time.Millisecond, Run: func(context.Context) error { panic("broken") }})
	admin := s.Admin()
	s.Work()
	apptest.Eventually(t, "two runs", func() bool { return jobNamed(t, admin, "boom").Failures >= 2 })
	if j := jobNamed(t, admin, "boom"); j.Runs < j.Failures || !strings.Contains(j.LastError, "broken") {
		t.Errorf("after the panics: %+v", j)
	}
	res := admin.Do(t.Context(), "GET", "/metrics", nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if want := `_job_runs_total{job="boom",result="error"}`; !strings.Contains(string(b), want) {
		t.Errorf("no %q in /metrics", want)
	}
}

// Stopping the background work returns only after the running jobs have.
func TestJobsStopAfterRunningJobs(t *testing.T) {
	t.Parallel()
	running, release := make(chan struct{}), make(chan struct{})
	var returned atomic.Bool
	s := withJobs(t, scheduler.Job{Name: "slow", Every: time.Hour, Run: func(ctx context.Context) error {
		close(running)
		<-ctx.Done()
		<-release
		returned.Store(true)
		return nil
	}})
	admin := s.Admin()
	stop := s.StartJobs(context.Background())
	admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/slow/run", nil, nil)
	<-running
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Error("stopped while a job was running")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-stopped
	if !returned.Load() {
		t.Error("stopped before the job returned")
	}
	admin.Want(http.StatusServiceUnavailable, "POST", "/api/v1/jobs/slow/run", nil, nil)
}

// A job does not run when who started it cannot be recorded, whether writing
// the entry or committing it fails.
func TestJobStartThatCannotBeRecorded(t *testing.T) {
	t.Parallel()
	for name, breaks := range map[string][]string{
		"write": {`CREATE TRIGGER no_job_run BEFORE INSERT ON audit_events WHEN NEW.action = 'job.run'
			BEGIN SELECT RAISE(ABORT, 'full'); END`},
		"commit": {
			`CREATE TABLE test_parent (id INTEGER PRIMARY KEY)`,
			`CREATE TABLE test_child (parent INTEGER REFERENCES test_parent DEFERRABLE INITIALLY DEFERRED)`,
			`CREATE TRIGGER no_job_run AFTER INSERT ON audit_events WHEN NEW.action = 'job.run'
				BEGIN INSERT INTO test_child VALUES (1); END`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var ran atomic.Int32
			s := withJobs(t, scheduler.Job{Name: "once", Every: time.Hour, Run: func(context.Context) error {
				ran.Add(1)
				return nil
			}})
			admin := s.Admin()
			s.Work()
			exec := func(query string) {
				if _, err := s.Store.Write().ExecContext(t.Context(), query); err != nil {
					t.Fatal(err)
				}
			}
			for _, q := range breaks {
				exec(q)
			}
			admin.Want(http.StatusInternalServerError, "POST", "/api/v1/jobs/once/run", nil, nil)
			apptest.Eventually(t, "no run in progress", func() bool { return !jobNamed(t, admin, "once").Running })
			if n := ran.Load(); n != 0 {
				t.Errorf("the job ran %d times", n)
			}

			// The next start is not held against the one that failed.
			exec(`DROP TRIGGER no_job_run`)
			admin.Want(http.StatusAccepted, "POST", "/api/v1/jobs/once/run", nil, nil)
			apptest.Eventually(t, "the run", func() bool { return ran.Load() == 1 })
		})
	}
}
