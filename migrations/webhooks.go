package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/sqlmigrate"
)

// noEvent is the filter of a webhook whose own filters match no event: the
// sender wants at least one, and no event has a name without a dot.
const noEvent = "none"

// What the sender takes as a filter: an event name, the start of names followed
// by ".*", or "*", at most 100 of them with names of at most 255 bytes.
const (
	senderFilters   = 100
	senderFilterLen = 255
)

var senderFilter = regexp.MustCompile(`^(\*|[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*(\.\*)?)$`)

// webhookTables are the tables of go-x webhook v0.2.0, copied: a later version
// of the module may create others, and this migration must stay as it is.
const webhookTables = `
CREATE TABLE webhook_endpoints (
    id                  TEXT    PRIMARY KEY,
    url                 TEXT    NOT NULL,
    description         TEXT    NOT NULL,
    events              TEXT    NOT NULL,
    secret              BLOB    NOT NULL,
    previous_secret     BLOB,
    previous_expires_at INTEGER NOT NULL DEFAULT 0,
    disabled_at         INTEGER NOT NULL DEFAULT 0,
    pace                TEXT    NOT NULL DEFAULT 'new',
    claim_seq           INTEGER NOT NULL DEFAULT 0,
    timeout_ms          INTEGER NOT NULL DEFAULT 0,
    max_attempts        INTEGER NOT NULL DEFAULT 0,
    version             INTEGER NOT NULL,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE TABLE webhook_events (
    id         TEXT    PRIMARY KEY,
    type       TEXT    NOT NULL,
    body       BLOB    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE webhook_deliveries (
    id               TEXT    PRIMARY KEY,
    event_id         TEXT    NOT NULL REFERENCES webhook_events (id) ON DELETE CASCADE,
    endpoint_id      TEXT    NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    state            TEXT    NOT NULL CHECK (state IN ('pending','sending','succeeded','failed')),
    attempts         INTEGER NOT NULL,
    next_at          INTEGER NOT NULL,
    lease_expires_at INTEGER NOT NULL DEFAULT 0,
    lease_token      TEXT    NOT NULL DEFAULT '',
    last_status      INTEGER NOT NULL DEFAULT 0,
    last_error       TEXT    NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    finished_at      INTEGER NOT NULL DEFAULT 0,
    UNIQUE (event_id, endpoint_id)
) STRICT;
CREATE INDEX webhook_deliveries_pending ON webhook_deliveries (endpoint_id, next_at) WHERE state = 'pending';
CREATE INDEX webhook_deliveries_finished ON webhook_deliveries (finished_at) WHERE finished_at > 0;
CREATE INDEX webhook_deliveries_endpoint ON webhook_deliveries (endpoint_id, id);
CREATE INDEX webhook_deliveries_state ON webhook_deliveries (state, id);

CREATE TABLE webhook_attempts (
    id          TEXT    PRIMARY KEY,
    delivery_id TEXT    NOT NULL REFERENCES webhook_deliveries (id) ON DELETE CASCADE,
    started_at  INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    status      INTEGER NOT NULL,
    error       TEXT    NOT NULL
) STRICT;
CREATE INDEX webhook_attempts_delivery ON webhook_attempts (delivery_id);
`

const (
	// tried is about when the latest attempt of an old delivery ended. Only a
	// success has its time; after a failure the next attempt was set to 30
	// seconds later, twice as much each time, at most 6 hours. ?1 is now.
	tried = `max(1, CASE
    WHEN status = 'succeeded' AND delivered_at > 0 THEN delivered_at
    WHEN status <> 'succeeded' AND next_attempt_at - min(15000 * (1 << min(attempts, 12)), 21600000) BETWEEN created_at AND ?1
        THEN next_attempt_at - min(15000 * (1 << min(attempts, 12)), 21600000)
    ELSE created_at END)`

	copyWebhooks = `INSERT INTO webhook_endpoints (id, url, description, events, secret, disabled_at, timeout_ms, max_attempts, version, created_at, updated_at)
SELECT id, url, '', event_types, secret, CASE enabled WHEN 1 THEN 0 ELSE max(1, updated_at) END, timeout_seconds * 1000, max_attempts,
    version, created_at, updated_at FROM webhooks`

	// An event was stored with each of its deliveries.
	copyEvents = `INSERT INTO webhook_events (id, type, body, created_at)
SELECT event_id, event_type, payload, created_at FROM webhook_deliveries_old
WHERE rowid IN (SELECT min(rowid) FROM webhook_deliveries_old GROUP BY event_id)`

	// "failed" was a delivery to be tried again, "dead" one that was given up.
	copyDeliveries = `INSERT INTO webhook_deliveries (id, event_id, endpoint_id, state, attempts, next_at, last_status, last_error, created_at, finished_at)
SELECT id, event_id, webhook_id, CASE status WHEN 'succeeded' THEN 'succeeded' WHEN 'dead' THEN 'failed' ELSE 'pending' END, attempts, next_attempt_at,
    response_status, last_error, created_at, CASE WHEN status IN ('succeeded', 'dead') THEN ` + tried + ` ELSE 0 END
FROM webhook_deliveries_old`

	// Of the attempts only the latest is known. The ID sorts before those of
	// later ones, which start with their time too.
	copyAttempts = `INSERT INTO webhook_attempts (id, delivery_id, started_at, duration_ms, status, error)
SELECT 'wha_' || replace(id, 'whd_', ''), id, max(1, ` + tried + ` - duration_ms), duration_ms, response_status, last_error
FROM webhook_deliveries_old WHERE attempts > 0 OR duration_ms > 0 OR response_status > 0`

	giveUpDisabled = `UPDATE webhook_deliveries SET state = 'failed', finished_at = ?1, last_error = 'the webhook is disabled'
WHERE state = 'pending' AND endpoint_id IN (SELECT id FROM webhook_endpoints WHERE disabled_at > 0)`

	// Each delivery with the request it would send now, against what it was.
	differs = `SELECT o.id FROM webhook_deliveries_old AS o LEFT JOIN webhook_deliveries AS d ON d.id = o.id LEFT JOIN webhook_events AS v ON v.id = d.event_id
WHERE d.id IS NULL OR v.id IS NOT o.event_id OR v.type IS NOT o.event_type OR v.body IS NOT o.payload OR d.endpoint_id IS NOT o.webhook_id LIMIT 1`

	// webhooks keeps what the sender does not have. Columns are dropped, not the
	// table: that would delete what refers to it.
	shrinkWebhooks = `
DROP TABLE webhook_deliveries_old;
ALTER TABLE webhooks DROP COLUMN url;
ALTER TABLE webhooks DROP COLUMN enabled;
ALTER TABLE webhooks DROP COLUMN event_types;
ALTER TABLE webhooks DROP COLUMN secret;
ALTER TABLE webhooks DROP COLUMN timeout_seconds;
ALTER TABLE webhooks DROP COLUMN max_attempts;
ALTER TABLE webhooks DROP COLUMN created_at;
ALTER TABLE webhooks DROP COLUMN updated_at;
ALTER TABLE webhooks DROP COLUMN version;`
)

// moveWebhooks hands the webhooks and their deliveries to go-x webhook. It is
// written in Go because a filter the module does not take is replaced by the
// names it matches among events, which the database does not know.
//
// Everything happens in the migration's transaction: after an error, or when
// the server is killed, the database is as it was and the next start begins
// again. Nothing is sent while it runs.
func moveWebhooks(events []string, log *slog.Logger) sqlmigrate.Migration {
	return sqlmigrate.Migration{Version: 3, Name: "webhooks_move", Func: func(ctx context.Context, tx *sql.Tx) error {
		m := webhookMove{tx: tx, log: log, events: events, now: time.Now().UnixMilli()}
		return m.run(ctx)
	}}
}

type webhookMove struct {
	tx     *sql.Tx
	log    *slog.Logger
	events []string
	now    int64
}

func (m *webhookMove) run(ctx context.Context) error {
	start := time.Now()
	if _, err := m.exec(ctx, "make room", `ALTER TABLE webhook_deliveries RENAME TO webhook_deliveries_old;`+webhookTables+
		`ALTER TABLE webhooks ADD COLUMN every_event INTEGER NOT NULL DEFAULT 0 CHECK (every_event IN (0, 1));`); err != nil {
		return err
	}
	// Only a tool that does not enforce foreign keys can leave these. They were
	// never sent, and there is no address to send them to.
	orphans, err := m.exec(ctx, "drop deliveries without a webhook", `DELETE FROM webhook_deliveries_old WHERE webhook_id NOT IN (SELECT id FROM webhooks)`)
	if err != nil {
		return err
	}
	if orphans > 0 {
		m.log.WarnContext(ctx, "webhooks: removed deliveries whose webhook does not exist", "count", orphans)
	}
	if _, err := m.exec(ctx, "copy the webhooks", copyWebhooks); err != nil {
		return err
	}
	if _, err := m.exec(ctx, "copy the events", copyEvents); err != nil {
		return err
	}
	deliveries, err := m.exec(ctx, "copy the deliveries", copyDeliveries, m.now)
	if err != nil {
		return err
	}
	if _, err := m.exec(ctx, "copy the attempts", copyAttempts, m.now); err != nil {
		return err
	}
	givenUp, err := m.exec(ctx, "give up what waits for a disabled webhook", giveUpDisabled, m.now)
	if err != nil {
		return err
	}
	// After that: what waits for a webhook that is disabled here is kept.
	webhooks, err := m.adapt(ctx)
	if err != nil {
		return err
	}
	var id string
	err = m.tx.QueryRowContext(ctx, differs).Scan(&id)
	if err == nil {
		return fmt.Errorf("the delivery %s would not be sent as it was stored: another delivery of its event has a different type or body", id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("compare the deliveries: %w", err)
	}
	if _, err := m.exec(ctx, "remove the old columns", shrinkWebhooks); err != nil {
		return err
	}
	if webhooks > 0 {
		m.log.InfoContext(ctx, "webhooks: moved to the new tables", "webhooks", webhooks, "deliveries", deliveries,
			"given_up_for_disabled_webhooks", givenUp, "duration", time.Since(start).String())
	}
	return nil
}

func (m *webhookMove) exec(ctx context.Context, what, query string, args ...any) (int64, error) {
	res, err := m.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return res.RowsAffected()
}

// adapt gives every webhook a form that the sender takes, so that it can still
// be changed and turned off, and returns how many there are.
func (m *webhookMove) adapt(ctx context.Context) (int, error) {
	type webhook struct{ id, url, filters string }
	var all []webhook
	rows, err := m.tx.QueryContext(ctx, `SELECT id, url, events FROM webhook_endpoints ORDER BY id`)
	if err != nil {
		return 0, fmt.Errorf("read the webhooks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w webhook
		if err := rows.Scan(&w.id, &w.url, &w.filters); err != nil {
			return 0, fmt.Errorf("read the webhooks: %w", err)
		}
		all = append(all, w)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read the webhooks: %w", err)
	}
	for _, w := range all {
		log := m.log.With("webhook", w.id)
		// A receiver never saw it: a fragment is not part of a request.
		if url, fragment, _ := strings.Cut(w.url, "#"); fragment != "" {
			log.WarnContext(ctx, "webhooks: removed the # and what follows it from the address")
			w.url = url
		}
		var old []string
		if err := json.Unmarshal([]byte(w.filters), &old); err != nil {
			return 0, fmt.Errorf("read the event filters of webhook %s: %w", w.id, err)
		}
		filters, disable := senderForm(old, m.events)
		if len(old) > 0 && !slices.Equal(filters, old) {
			log.WarnContext(ctx, "webhooks: replaced event filters by the events they match", "before", old, "after", filters)
		}
		if disable {
			log.WarnContext(ctx, "webhooks: disabled a webhook whose event filters match no event")
		}
		list, err := json.Marshal(filters)
		if err != nil {
			return 0, err
		}
		if _, err := m.exec(ctx, "store webhook "+w.id, `UPDATE webhook_endpoints SET url = ?1, events = ?2,
			disabled_at = CASE WHEN ?3 AND disabled_at = 0 THEN ?4 ELSE disabled_at END WHERE id = ?5`, w.url, string(list), disable, m.now, w.id); err != nil {
			return 0, err
		}
		if _, err := m.exec(ctx, "store webhook "+w.id, `UPDATE webhooks SET every_event = ? WHERE id = ?`, len(old) == 0, w.id); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

// senderForm returns filters that the sender takes in place of old ones, and
// whether nothing is left that they match. It never matches an event that the
// old ones did not. A filter that the sender takes stays as it is.
func senderForm(old, events []string) (filters []string, none bool) {
	if len(old) == 0 {
		return []string{"*"}, false
	}
	takes := func(f string) bool {
		return senderFilter.MatchString(f) && len(strings.TrimSuffix(f, ".*")) <= senderFilterLen
	}
	if len(old) <= senderFilters && !slices.ContainsFunc(old, func(f string) bool { return !takes(f) }) {
		return old, false
	}
	matches := func(f, name string) bool {
		ok, _ := path.Match(f, name) // as webhooks were matched until now
		return ok
	}
	add := func(f string) {
		if !slices.Contains(filters, f) {
			filters = append(filters, f)
		}
	}
	for _, f := range old {
		if takes(f) {
			add(f)
			continue
		}
		for _, name := range events {
			if matches(f, name) {
				add(name)
			}
		}
	}
	if len(filters) > senderFilters {
		// Names that no event has, or that a prefix covers, say nothing. What is
		// still too long is matched, and has to be shortened with the next change.
		patterns := slices.DeleteFunc(slices.Clone(filters), func(f string) bool { return !strings.HasSuffix(f, "*") })
		filters = slices.DeleteFunc(filters, func(f string) bool {
			return !slices.Contains(patterns, f) &&
				(!slices.Contains(events, f) || slices.ContainsFunc(patterns, func(p string) bool { return matches(p, f) }))
		})
	}
	if len(filters) == 0 {
		return []string{noEvent}, true
	}
	return filters, false
}
