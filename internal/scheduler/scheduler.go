// Package scheduler runs the server's recurring work and remembers how it
// went. The timing is go-x jobs.Periodic; this adds a status people can read
// and a way to start a job by hand.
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

type entry struct {
	job    Job
	status Status
}

// Scheduler runs jobs. Create it with New.
type Scheduler struct {
	st  *store.Store
	log *slog.Logger

	// Observe, when set before Start, hears of every finished run.
	Observe func(name string, started time.Time, err error)

	mu      sync.Mutex
	entries []*entry
	ctx     context.Context // of Start; nil before it and after it ends
	wg      sync.WaitGroup
}

// New returns a scheduler of the given jobs. Their names must differ.
func New(st *store.Store, log *slog.Logger, list ...Job) (*Scheduler, error) {
	s := &Scheduler{st: st, log: log}
	for _, j := range list {
		if j.Name == "" || j.Every <= 0 || j.Run == nil || s.find(j.Name) != nil {
			return nil, fmt.Errorf("scheduler: job %q is incomplete or listed twice", j.Name)
		}
		s.entries = append(s.entries, &entry{job: j, status: Status{Name: j.Name, Description: j.Description, IntervalSeconds: int64(j.Every.Seconds())}})
	}
	return s, nil
}

func (s *Scheduler) find(name string) *entry {
	i := slices.IndexFunc(s.entries, func(e *entry) bool { return e.job.Name == name })
	if i < 0 {
		return nil
	}
	return s.entries[i]
}

// Start runs every job at its interval until ctx ends. Wait waits for the
// runs in progress then.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
	for _, e := range s.entries {
		e.status.NextRunAt = time.Now().Add(e.job.Every)
		s.wg.Go(func() {
			_ = jobs.Periodic(ctx, e.job.Name, e.job.Every, func(ctx context.Context) error {
				if s.begin(e) {
					s.run(store.System(ctx, e.job.Name), e)
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				e.status.NextRunAt = time.Now().Add(e.job.Every)
				return nil
			})
		})
	}
}

// Wait returns when no job runs any more; call it after the context of Start
// ended.
func (s *Scheduler) Wait() {
	s.mu.Lock()
	s.ctx = nil
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Scheduler) begin(e *entry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.status.Running {
		return false
	}
	e.status.Running, e.status.LastRunAt = true, time.Now()
	return true
}

func (s *Scheduler) run(ctx context.Context, e *entry) {
	start := time.Now()
	err := protect(ctx, e.job.Run)
	s.mu.Lock()
	e.status.Running, e.status.LastDurationMS, e.status.LastError = false, time.Since(start).Milliseconds(), ""
	e.status.Runs++
	if err != nil {
		e.status.Failures++
		e.status.LastError = err.Error()
	}
	s.mu.Unlock()
	if s.Observe != nil {
		s.Observe(e.job.Name, start, err)
	}
	if err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "job failed", "job", e.job.Name, "error", err)
	}
}

func protect(ctx context.Context, f func(context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return f(ctx)
}

// List returns every job, in the order they were given to New.
func (s *Scheduler) List() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Status, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e.view())
	}
	return out
}

func (e *entry) view() Status {
	v := e.status
	if v.Running {
		v.NextRunAt = time.Time{}
	}
	return v
}

// Trigger starts a job now, in the background, and returns its status. The
// job runs as the caller in the audit log. Its schedule does not change.
func (s *Scheduler) Trigger(ctx context.Context, name string) (Status, error) {
	e := s.find(name)
	if e == nil {
		return Status{}, apperr.New(apperr.CodeNotFound, "no such job")
	}
	s.mu.Lock()
	base := s.ctx
	s.mu.Unlock()
	if base == nil || base.Err() != nil {
		return Status{}, apperr.New(apperr.CodeUnavailable, "the server is starting or stopping")
	}
	if !s.begin(e) {
		return Status{}, ErrRunning
	}
	if err := s.st.Tx(ctx, "job.run", func(tx *sqlitedb.Tx) error {
		return s.st.Audit.RecordTx(ctx, tx, audit.Event{Action: "job.run", Target: audit.Target{Kind: "job", ID: name, Name: name}})
	}); err != nil {
		s.mu.Lock()
		e.status.Running = false
		s.mu.Unlock()
		return Status{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil { // Wait may have returned already
		e.status.Running = false
		return Status{}, apperr.New(apperr.CodeUnavailable, "the server is stopping")
	}
	// The run outlives the request, but not the server. It is the job's own
	// work once started, so what it writes does not depend on the caller.
	runCtx, cancel := context.WithCancel(store.Unconfirmed(context.WithoutCancel(ctx)))
	stop := context.AfterFunc(base, cancel)
	s.wg.Go(func() {
		defer cancel()
		defer stop()
		s.run(runCtx, e)
		if err := s.notify(runCtx, name); err != nil && !errors.Is(err, context.Canceled) {
			s.log.ErrorContext(runCtx, "announce a finished job", "job", name, "error", err)
		}
	})
	return e.view(), nil
}

// notify tells watching browsers that a job someone started has finished.
func (s *Scheduler) notify(ctx context.Context, name string) error {
	return s.st.Tx(ctx, "job.finished", func(tx *sqlitedb.Tx) error {
		return s.st.Notify(ctx, tx, store.Change{Kind: "job", Action: "update", ID: name})
	})
}
