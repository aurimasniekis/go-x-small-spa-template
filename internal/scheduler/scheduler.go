// Package scheduler runs the server's recurring work. The timing, the state and
// the one run at a time are go-x jobs.Scheduler; this names the job as the one
// who writes, counts its runs and records who started it by hand.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/jobs"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Job is recurring work. Run must return soon after its context ends, and
// must be safe to run at any time: people can start it.
type Job struct {
	Name, Description string
	Every             time.Duration
	Run               func(context.Context) error
}

// Status is a job and how its runs went since the server started.
type Status struct {
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	IntervalSeconds int64     `json:"interval_seconds"`
	Running         bool      `json:"running"`
	LastRunAt       time.Time `json:"last_run_at,omitzero" doc:"When the latest run started; absent before the first"`
	LastDurationMS  int64     `json:"last_duration_ms"`
	LastError       string    `json:"last_error" doc:"Empty when the latest run succeeded"`
	NextRunAt       time.Time `json:"next_run_at,omitzero" doc:"Absent while the job is running"`
	Runs            int64     `json:"runs" doc:"Finished runs since the server started"`
	Failures        int64     `json:"failures" doc:"Failed runs since the server started"`
}

// ErrRunning is returned by Trigger while the job runs.
var ErrRunning = apperr.New(apperr.CodeConflict, "the job is already running")

var errUnrecorded = errors.New("the job did not run: who started it could not be recorded")

// start holds back a run started by hand until its audit entry is stored.
type start struct {
	mu         sync.Mutex
	unrecorded bool // the entry of the run that was just started was lost
}

func (s *start) lost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	lost := s.unrecorded
	s.unrecorded = false
	return lost
}

// Scheduler runs jobs. Create it with New.
type Scheduler struct {
	st     *store.Store
	core   *jobs.Scheduler
	starts map[string]*start

	// Observe, when set before Run, hears of every finished run.
	Observe func(name string, started time.Time, err error)
}

// New returns a scheduler of the given jobs. Their names must differ.
func New(st *store.Store, log *slog.Logger, list ...Job) (*Scheduler, error) {
	s := &Scheduler{st: st, starts: map[string]*start{}}
	tasks := make([]jobs.Task, 0, len(list))
	for _, j := range list {
		if j.Run == nil {
			return nil, fmt.Errorf("scheduler: job %q has nothing to run", j.Name)
		}
		held := &start{}
		s.starts[j.Name] = held
		tasks = append(tasks, jobs.Task{Name: j.Name, Description: j.Description, Every: j.Every, Run: s.wrap(j, held)})
	}
	var err error
	if s.core, err = jobs.NewScheduler(tasks, jobs.WithSchedulerLogger(log)); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	return s, nil
}

// wrap makes j the actor of what it writes, also when someone started it, and
// reports the run. A panic goes on to go-x, which counts and logs it.
func (s *Scheduler) wrap(j Job, held *start) func(context.Context) error {
	return func(ctx context.Context) error {
		if held.lost() {
			return errUnrecorded
		}
		started, outcome := time.Now(), jobs.ErrPanic // unless Run returns
		defer func() {
			if s.Observe != nil {
				s.Observe(j.Name, started, outcome)
			}
		}()
		outcome = j.Run(store.System(ctx, j.Name))
		return outcome
	}
}

// Run runs every job at its interval until ctx ends, and returns once the runs
// in progress then have.
func (s *Scheduler) Run(ctx context.Context) error { return s.core.Run(ctx) }

// Ready returns once Run, which another goroutine calls, has scheduled every
// job, or ctx has ended. Until then Trigger answers that the server is starting.
func (s *Scheduler) Ready(ctx context.Context) {
	idle := func(t jobs.TaskStatus) bool { return t.NextRun.IsZero() && !t.Running }
	for ctx.Err() == nil && slices.ContainsFunc(s.core.Status(), idle) {
		time.Sleep(time.Millisecond)
	}
}

// List returns every job, in the order they were given to New.
func (s *Scheduler) List() []Status {
	list := s.core.Status()
	out := make([]Status, 0, len(list))
	for _, t := range list {
		out = append(out, view(t))
	}
	return out
}

func view(t jobs.TaskStatus) Status {
	return Status{Name: t.Name, Description: t.Description, IntervalSeconds: int64(t.Every.Seconds()), Running: t.Running,
		LastRunAt: t.LastRun, LastDurationMS: t.Duration.Milliseconds(), LastError: t.LastError, NextRunAt: t.NextRun,
		Runs: int64(t.Runs), Failures: int64(t.Failures)}
}

// Trigger starts a job now, in the background, and returns its status. The
// audit log has the caller as the one who started it; what the run writes is
// recorded as the job. The next scheduled run is one interval after it.
func (s *Scheduler) Trigger(ctx context.Context, name string) (Status, error) {
	held := s.starts[name]
	if held == nil {
		return Status{}, apperr.New(apperr.CodeNotFound, "no such job")
	}
	// Answered before anything is waited for. go-x checks again at the start.
	if slices.ContainsFunc(s.core.Status(), func(t jobs.TaskStatus) bool { return t.Name == name && t.Running }) {
		return Status{}, ErrRunning
	}
	// The run waits for this lock, so it does nothing before its entry is stored.
	held.mu.Lock()
	defer held.mu.Unlock()
	var started time.Time
	err := s.st.Tx(ctx, "job.run", func(tx *sqlitedb.Tx) error {
		if err := s.st.Audit.RecordTx(ctx, tx, audit.Event{Action: "job.run", Target: audit.Target{Kind: "job", ID: name, Name: name}}); err != nil {
			return err
		}
		if !started.IsZero() {
			return nil // the transaction runs again after a busy database
		}
		// Last, so that a failed audit write starts nothing.
		at := time.Now().UTC()
		switch err := s.core.Start(name); {
		case errors.Is(err, jobs.ErrRunning):
			return ErrRunning
		case errors.Is(err, jobs.ErrNotRunning):
			return apperr.New(apperr.CodeUnavailable, "the server is starting or stopping")
		case err != nil:
			return err
		}
		started = at
		return nil
	})
	if err != nil {
		if !started.IsZero() {
			held.unrecorded = true // the run takes it back; no other start can set it meanwhile
		}
		return Status{}, err
	}
	all := s.List()
	out := all[slices.IndexFunc(all, func(j Status) bool { return j.Name == name })]
	// go-x sets the time when the run begins, which may not have happened yet.
	if out.LastRunAt.Before(started) {
		out.LastRunAt = started
	}
	return out, nil
}
