package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
)

// How long a failed load of the roles waits before it is tried again: the first
// time, and at most.
const (
	reloadAgain = 100 * time.Millisecond
	reloadSlow  = 10 * time.Second
)

// rights says what users hold to streams, which outlive the request that was
// authorized. While the roles are being changed, or after they could not be
// loaded, it has no answer and streams wait.
type rights struct {
	log  *slog.Logger
	ctx  context.Context // ends when rights is closed
	stop context.CancelFunc
	wg   sync.WaitGroup

	// loading lets one load run at a time, so that their outcomes are taken in
	// the order they ran.
	loading sync.Mutex
	load    func(context.Context) error // of engine

	mu       sync.Mutex // guards what follows
	engine   *rbac.Engine
	gen      uint64 // grows with every load: older answers no longer count
	changing int    // changes that may be committed and are not loaded
	failed   bool   // the last load did: engine may hold old roles
	retrying bool
	wait     chan struct{} // closed when there are answers again; nil while there are
}

func newRights(ctx context.Context, engine *rbac.Engine, log *slog.Logger) *rights {
	r := &rights{log: log, engine: engine, load: engine.Reload, gen: 1}
	r.ctx, r.stop = context.WithCancel(context.WithoutCancel(ctx))
	return r
}

// Changing implements identity.Access. It is called before a change to the
// roles is committed, and the function it returns after the transaction ended:
// that loads them.
func (r *rights) Changing() func(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changing++
	r.settle()
	return func(ctx context.Context) error {
		// A caller that hangs up must not leave the roles unloaded.
		err := r.reload(context.WithoutCancel(ctx))
		r.mu.Lock()
		defer r.mu.Unlock()
		r.changing--
		r.settle()
		return err
	}
}

func (r *rights) reload(ctx context.Context) error {
	r.loading.Lock()
	defer r.loading.Unlock()
	err := r.load(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.failed = err != nil
	if r.failed {
		r.log.ErrorContext(ctx, "cannot load the roles: live updates wait until it works", "error", err)
		if !r.retrying && r.ctx.Err() == nil {
			r.retrying = true
			r.wg.Go(r.retry)
		}
	}
	r.settle()
	return err
}

// settle opens or closes wait to match the state. The caller holds mu.
func (r *rights) settle() {
	switch pending := r.changing > 0 || r.failed; {
	case pending && r.wait == nil:
		r.wait = make(chan struct{})
	case !pending && r.wait != nil:
		close(r.wait)
		r.wait = nil
	}
}

func (r *rights) retry() {
	for after := reloadAgain; ; after = min(2*after, reloadSlow) {
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(after):
		}
		_ = r.reload(r.ctx) // logged there
		r.mu.Lock()
		r.retrying = r.failed
		done := !r.failed
		r.mu.Unlock()
		if done {
			return
		}
	}
}

// current returns the engine to ask and the generation of its answers, waiting
// while there are none. ok is false when ctx ended first.
func (r *rights) current(ctx context.Context) (engine *rbac.Engine, gen uint64, ok bool) {
	for {
		r.mu.Lock()
		wait, engine, gen := r.wait, r.engine, r.gen
		r.mu.Unlock()
		if wait == nil {
			return engine, gen, true
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, 0, false
		}
	}
}

// close ends the retries and waits for one that runs.
func (r *rights) close() {
	r.mu.Lock()
	r.stop()
	r.mu.Unlock()
	r.wg.Wait()
}
