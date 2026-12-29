package publish

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"
	"github.com/aurimasniekis/go-x/webhook"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

const (
	// triedSQL is how many attempts have ended: go-x counts one when it begins.
	triedSQL = `(d.attempts - (d.state = 'sending'))`
	// statusSQL is the state as the API names it. go-x has "failed" for what is
	// given up, and "pending" also for what is tried again.
	statusSQL = `CASE d.state WHEN 'succeeded' THEN 'succeeded' WHEN 'failed' THEN 'dead' ELSE iif(` + triedSQL + ` > 0, 'failed', 'pending') END`

	selectDeliveries = `SELECT d.id, d.endpoint_id, d.event_id, v.type, ` + statusSQL + `, d.state = 'sending', ` + triedSQL + `, d.next_at, d.last_status,
	coalesce((SELECT a.duration_ms FROM webhook_attempts a WHERE a.delivery_id = d.id ORDER BY a.id DESC LIMIT 1), 0), d.last_error, d.created_at, d.finished_at
	FROM webhook_deliveries d CROSS JOIN webhook_events v ON v.id = d.event_id`
)

// inStatus are the conditions of the states of the API.
//
//nolint:gochecknoglobals // read-only table
var inStatus = map[string]string{
	"pending":   `d.state IN ('pending', 'sending') AND ` + triedSQL + ` = 0`,
	"failed":    `d.state IN ('pending', 'sending') AND ` + triedSQL + ` > 0`,
	"succeeded": `d.state = 'succeeded'`,
	"dead":      `d.state = 'failed'`,
}

func scanDelivery(scan func(...any) error) (Delivery, error) {
	var d Delivery
	var next, created, finished int64
	err := scan(&d.ID, &d.WebhookID, &d.EventID, &d.EventType, &d.Status, &d.sending, &d.Attempts, &next, &d.ResponseStatus, &d.DurationMS, &d.LastError,
		&created, &finished)
	d.CreatedAt = sqlitedb.FromMillis(created)
	if !d.ended() {
		d.NextAttemptAt = sqlitedb.FromMillis(next)
	}
	if d.Status == "succeeded" {
		d.DeliveredAt = sqlitedb.FromMillis(finished)
	}
	return d, err
}

// Delivery reads one delivery.
func (w *Webhooks) Delivery(ctx context.Context, id string) (Delivery, error) {
	return getDelivery(ctx, w.st.Read(), id)
}

func getDelivery(ctx context.Context, q settings.Querier, id string) (Delivery, error) {
	d, err := scanDelivery(q.QueryRowContext(ctx, selectDeliveries+` WHERE d.id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return d, apperr.New(apperr.CodeNotFound, "no such delivery")
	}
	return d, err
}

// DeliveryQuery selects deliveries.
type DeliveryQuery struct {
	WebhookID, Status string
	// BeforeID is the last delivery already seen; empty: from the newest.
	BeforeID string
	Limit    int
}

// Deliveries lists deliveries, newest first: their IDs start with the time.
func (w *Webhooks) Deliveries(ctx context.Context, q DeliveryQuery) ([]Delivery, error) {
	where, args := []string{"1"}, []any{}
	if q.WebhookID != "" {
		where, args = append(where, `d.endpoint_id = ?`), append(args, q.WebhookID)
	}
	if q.BeforeID != "" {
		where, args = append(where, `d.id < ?`), append(args, q.BeforeID)
	}
	if q.Status != "" {
		cond, known := inStatus[q.Status]
		if !known {
			return []Delivery{}, nil
		}
		where = append(where, cond)
	}
	rows, err := w.st.Read().QueryContext(ctx, selectDeliveries+` WHERE `+strings.Join(where, " AND ")+` ORDER BY d.id DESC LIMIT ?`, append(args, q.Limit)...)
	return store.Collect(rows, err, func(r *sql.Rows) (Delivery, error) { return scanDelivery(r.Scan) })
}

// Test sends a webhook.test event to one webhook and returns the result, or
// the delivery as it still waits when that takes too long.
func (w *Webhooks) Test(ctx context.Context, webhookID string) (Delivery, error) {
	h, err := w.Get(ctx, webhookID)
	if err != nil {
		return Delivery{}, err
	}
	eventID, err := ulid.NewPrefixed("evt")
	if err != nil {
		return Delivery{}, err
	}
	body, err := json.Marshal(Envelope{ID: eventID, Source: config.Name, Type: TypeOf(testEvent), Subject: h.ID, Time: time.Now().UTC(),
		SpecVersion: "1.0", Data: map[string]any{"webhook": h.Name, "message": "This is a test delivery from " + config.Title + "."}})
	if err != nil {
		return Delivery{}, err
	}
	var id string
	told := make(chan struct{}, 1)
	defer func() { w.forget(id, told) }()
	if err := w.st.Tx(ctx, "webhook.test", func(tx *sqlitedb.Tx) error {
		// The delivery of a try before this one was rolled back.
		w.forget(id, told)
		_, err := w.hooks.Enqueue(ctx, tx, webhook.Event{ID: eventID, Type: testEvent, Body: body, EndpointID: h.ID})
		switch {
		case errors.Is(err, webhook.ErrEndpointDisabled):
			return apperr.New(apperr.CodeConflict, "the webhook is disabled")
		case errors.Is(err, webhook.ErrNotFound):
			return apperr.New(apperr.CodeNotFound, "no such webhook")
		case err != nil:
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM webhook_deliveries WHERE event_id = ?`, eventID).Scan(&id); err != nil {
			return err
		}
		w.expect(id, told)
		// With the delivery, which is sent only once both are committed.
		cur, err := getWebhook(ctx, tx, h.ID) // the address as it is now
		if err != nil {
			return err
		}
		return w.record(ctx, tx, "test", cur, map[string]any{"delivery_id": id, "event_id": eventID})
	}); err != nil {
		return Delivery{}, err
	}
	return w.result(ctx, h, id, 0, told)
}

// Retry sends a delivery that failed or was given up again, now, with all its
// attempts before it. It returns the result as Test does. A delivery of a
// disabled webhook waits until that is enabled.
func (w *Webhooks) Retry(ctx context.Context, id string) (Delivery, error) {
	var h Webhook
	tried := 0
	told := make(chan struct{}, 1)
	w.expect(id, told)
	defer w.forget(id, told)
	err := w.st.Tx(ctx, "webhook.retry", func(tx *sqlitedb.Tx) error {
		// A try that was rolled back may have seen the delivery on its way.
		tried = 0
		d, err := getDelivery(ctx, tx, id)
		if err != nil {
			return err
		}
		if d.Status != "failed" && d.Status != "dead" {
			return apperr.New(apperr.CodeConflict, "only a failed delivery can be sent again")
		}
		if h, err = getWebhook(ctx, tx, d.WebhookID); err != nil {
			return err
		}
		if d.sending {
			// It is on its way at this moment. A second request would be one too many.
			tried = d.Attempts
			return nil
		}
		// go-x starts the count again only for what was given up.
		if _, err := tx.ExecContext(ctx, `UPDATE webhook_deliveries SET attempts = 0 WHERE id = ? AND state = 'pending'`, id); err != nil {
			return err
		}
		if err := w.hooks.Retry(ctx, tx, id); err != nil {
			return err
		}
		// With the change, so that nothing is sent without its entry.
		return w.record(ctx, tx, "retry", h, map[string]any{"delivery_id": id, "event_id": d.EventID})
	})
	if err != nil {
		return Delivery{}, err
	}
	return w.result(ctx, h, id, tried, told)
}

// result waits until a delivery ended or was tried more than tried times, and
// returns it. It waits for one attempt and a little longer: other deliveries
// can be in front of it.
func (w *Webhooks) result(ctx context.Context, h Webhook, id string, tried int, told <-chan struct{}) (Delivery, error) {
	late := time.NewTimer(time.Duration(h.TimeoutSeconds)*time.Second + answerGrace)
	defer late.Stop()
	// go-x stores an attempt also when it cannot tell about it.
	look := time.NewTicker(time.Second)
	defer look.Stop()
	for waited := !h.Enabled; ; {
		d, err := w.Delivery(ctx, id)
		if err != nil || waited || d.ended() || d.Attempts > tried {
			return d, err
		}
		select {
		case <-ctx.Done():
			return Delivery{}, ctx.Err()
		case <-told:
		case <-look.C:
		case <-late.C:
			waited = true
		}
	}
}

// expect makes attempts of a delivery known on told until forget is called.
func (w *Webhooks) expect(id string, told chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waiting[id] = append(w.waiting[id], told)
}

func (w *Webhooks) forget(id string, told chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waiting[id] = slices.DeleteFunc(w.waiting[id], func(c chan struct{}) bool { return c == told })
	if len(w.waiting[id]) == 0 {
		delete(w.waiting, id)
	}
}

func (w *Webhooks) tell(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.waiting[id] {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// CountByStatus counts the deliveries in each state.
func (w *Webhooks) CountByStatus(ctx context.Context) (map[string]int64, error) {
	type count struct {
		status string
		n      int64
	}
	rows, err := w.st.Read().QueryContext(ctx, `SELECT `+statusSQL+` AS status, count(*) FROM webhook_deliveries d GROUP BY 1`)
	counts, err := store.Collect(rows, err, func(r *sql.Rows) (c count, err error) {
		err = r.Scan(&c.status, &c.n)
		return c, err
	})
	out := map[string]int64{}
	for _, c := range counts {
		out[c.status] = c.n
	}
	return out, err
}

// The size of the text of rows, counted as go-x does for its preview.
const (
	deliveryBytes = `octet_length(id) + octet_length(event_id) + octet_length(endpoint_id) + octet_length(state) + octet_length(lease_token) + octet_length(last_error)`
	attemptBytes  = `octet_length(id) + octet_length(delivery_id) + octet_length(error)`
	eventBytes    = `octet_length(id) + octet_length(type) + octet_length(body)`
)

// Size measures all deliveries with their events and attempts. oldest is zero
// when there is none.
func (w *Webhooks) Size(ctx context.Context) (deliveries, bytes int64, oldest time.Time, err error) {
	var at int64
	err = w.st.Read().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM webhook_deliveries), (SELECT coalesce(sum(`+deliveryBytes+`), 0) FROM webhook_deliveries)
		+ (SELECT coalesce(sum(`+attemptBytes+`), 0) FROM webhook_attempts) + (SELECT coalesce(sum(`+eventBytes+`), 0) FROM webhook_events),
		(SELECT coalesce(min(created_at), 0) FROM webhook_deliveries)`).Scan(&deliveries, &bytes, &at)
	if at > 0 {
		oldest = sqlitedb.FromMillis(at)
	}
	return deliveries, bytes, oldest, err
}

// PurgePreview measures what Purge would remove.
func (w *Webhooks) PurgePreview(ctx context.Context, before time.Time) (deliveries, bytes int64, err error) {
	return w.hooks.PurgePreview(ctx, before)
}

// batch is how many deliveries go-x removes in one transaction.
const batch = 500

// Purge removes the deliveries that ended before the time, delivered or given
// up, in batches with a transaction for each. check, which may be nil, runs
// first in every one and stops the rest with its error. It returns what was
// removed, also with an error.
func (w *Webhooks) Purge(ctx context.Context, before time.Time, check func(context.Context, *sqlitedb.Tx) error) (deliveries, bytes int64, err error) {
	for more := true; more; {
		var n, size int64
		err := w.st.DB.Tx(ctx, "webhook.purge", func(tx *sqlitedb.Tx) error {
			if check != nil {
				if err := check(ctx, tx); err != nil {
					return err
				}
			}
			// In the transaction that deletes, so that cleanups at the same time
			// each count their own. An event goes with its last delivery.
			if err := tx.QueryRowContext(ctx, `WITH p AS MATERIALIZED (SELECT id, event_id FROM webhook_deliveries WHERE finished_at > 0 AND finished_at < ?1 ORDER BY finished_at LIMIT ?2)
				SELECT (SELECT coalesce(sum(`+deliveryBytes+`), 0) FROM webhook_deliveries WHERE id IN (SELECT id FROM p))
				+ (SELECT coalesce(sum(`+attemptBytes+`), 0) FROM webhook_attempts WHERE delivery_id IN (SELECT id FROM p))
				+ (SELECT coalesce(sum(`+eventBytes+`), 0) FROM webhook_events AS v WHERE id IN (SELECT event_id FROM p)
					AND NOT EXISTS (SELECT 1 FROM webhook_deliveries AS d WHERE d.event_id = v.id AND d.id NOT IN (SELECT id FROM p)))`,
				before.UnixMilli(), batch).Scan(&size); err != nil {
				return err
			}
			var err error
			n, more, err = w.hooks.PurgeTx(ctx, tx, before)
			return err
		})
		if err != nil {
			return deliveries, bytes, err
		}
		deliveries, bytes = deliveries+n, bytes+size
	}
	return deliveries, bytes, nil
}
