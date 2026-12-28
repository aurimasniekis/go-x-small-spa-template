package publish

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// How long GiveUp waits for an attempt that is under way: a little longer than
// one publish may take.
const (
	giveUpPause = 250 * time.Millisecond
	giveUpTries = int((publishTimeout + time.Second) / giveUpPause)
)

// eventKind is what the audit log calls an event of the outbox.
const eventKind = "pulse_event"

// The refusals of GiveUp. A conflict says that the event is not the first one
// that waits any more. While it is, the answer is another one.
var (
	errNotFirst   = apperr.New(apperr.CodeConflict, "this is not the first waiting event: it was sent or given up meanwhile")
	errNotRefused = apperr.New(apperr.CodeUnavailable,
		"Pulse does not refuse this event at the moment, so it still waits. Look at the status again in a few minutes")
	errBeingSent = apperr.New(apperr.CodeUnavailable, "the event is being sent right now, so it still waits. Try again")
)

// first is the ID of the first waiting event, or "".
func (p *Pulse) first(ctx context.Context) (id string, err error) {
	// The order of the relay.
	err = p.st.Read().QueryRowContext(ctx, `SELECT id FROM event_outbox
WHERE published_at IS NULL AND dead_at IS NULL ORDER BY created_at, rowid LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// GiveUp drops the event that Pulse refuses at the head of the queue, so that
// the ones behind it are sent. The change and its audit entry are one
// transaction. ctx must be that of a request.
func (p *Pulse) GiveUp(ctx context.Context, id string) (PulseStatus, error) {
	for try := 1; ; try++ {
		// Asked again after each wait: the attempt that was under way may have
		// sent the event, or found Pulse gone.
		r := p.refusedNow()
		if r == nil || r.ID != id {
			first, err := p.first(ctx)
			switch {
			case err != nil:
				return PulseStatus{}, err
			case first != id:
				return PulseStatus{}, errNotFirst
			}
			return PulseStatus{}, errNotRefused
		}
		err := p.st.Tx(ctx, eventKind+".give_up", func(tx *sqlitedb.Tx) error {
			if err := p.relay.GiveUp(ctx, tx, id, "by an administrator"); err != nil {
				return err
			}
			return p.st.Record(ctx, tx, store.Change{Kind: eventKind, Action: "give_up", ID: id, Name: r.Subject})
		})
		switch {
		case err == nil:
			p.gone(id)
			return p.Status(ctx)
		case errors.Is(err, outbox.ErrNotFirst), errors.Is(err, outbox.ErrNotPending):
			return PulseStatus{}, errNotFirst
		case !errors.Is(err, outbox.ErrBeingSent):
			return PulseStatus{}, err
		case try >= giveUpTries:
			return PulseStatus{}, errBeingSent
		}
		select {
		case <-ctx.Done():
			return PulseStatus{}, ctx.Err()
		case <-time.After(giveUpPause):
		}
	}
}

// gone forgets what was noted about an event that no longer waits.
func (p *Pulse) gone(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.head != nil && p.head.ID == id {
		p.head = nil
	}
	if p.sendID == id {
		// The next event starts its own run of refusals.
		p.sendErr, p.refused = "", time.Time{}
	}
}

// SendAgain puts an event that was given up back into the queue. It is the
// oldest then, so the later ones wait for it again.
//
// The outbox cannot do this inside a transaction. The request is recorded
// first: after a stop or a failure in between, the log has it, the event is
// still given up, and asking again works.
func (p *Pulse) SendAgain(ctx context.Context, id string) (PulseStatus, error) {
	// One at a time: the second of two must no longer find the event, and
	// record nothing.
	p.again.Lock()
	defer p.again.Unlock()
	missing := apperr.New(apperr.CodeNotFound, "no given up event has this ID; it may be waiting again, or removed by the retention")
	err := p.st.Tx(ctx, eventKind+".send_again", func(tx *sqlitedb.Tx) error {
		var subject string
		err := tx.QueryRowContext(ctx, `SELECT subject FROM event_outbox WHERE id = ? AND dead_at IS NOT NULL`, id).Scan(&subject)
		if errors.Is(err, sql.ErrNoRows) {
			return missing
		}
		if err != nil {
			return err
		}
		return p.st.Record(ctx, tx, store.Change{Kind: eventKind, Action: "send_again", ID: id, Name: subject})
	})
	if err != nil {
		return PulseStatus{}, err
	}
	// Recorded, so it is done also for a caller who has left.
	err = p.relay.Requeue(context.WithoutCancel(ctx), id)
	if errors.Is(err, outbox.ErrNotFound) {
		return PulseStatus{}, missing
	}
	if err != nil {
		return PulseStatus{}, err
	}
	p.relay.Kick()
	return p.Status(ctx)
}
