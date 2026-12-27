package publish

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/netpolicy"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Headers of a delivery. The name, unlike the title, is always a valid one.
const (
	HeaderSignature = config.Name + "-Signature"
	headerEventID   = config.Name + "-Event-Id"
	headerEventType = config.Name + "-Event-Type"
	headerDelivery  = config.Name + "-Delivery-Id"
)

// Webhook is an outbound HTTP destination for events.
type Webhook struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	URL            string    `json:"url"`
	Enabled        bool      `json:"enabled"`
	EventTypes     []string  `json:"event_types" doc:"Event names or patterns; empty: all"`
	SecretHint     string    `json:"secret_hint" doc:"Last characters of the signing secret"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	MaxAttempts    int       `json:"max_attempts"`
	LastStatus     string    `json:"last_status" enum:",ok,failing" doc:"How the latest delivery ended; empty: none yet"`
	LastDeliveryAt time.Time `json:"last_delivery_at,omitzero"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Version        int64     `json:"version"`
}

// VersionOf is the ETag source: a delivery does not change what an edit is
// based on.
func (w Webhook) VersionOf() any { return w.Version }

// WebhookInput creates or changes a webhook.
type WebhookInput struct {
	Name           string   `json:"name" minLength:"1" maxLength:"100"`
	URL            string   `json:"url" maxLength:"2000"`
	Enabled        bool     `json:"enabled"`
	EventTypes     []string `json:"event_types" maxItems:"100" doc:"Event names such as user.created, prefixes such as user.*, or * for all; empty: all. A change may keep other patterns the webhook already has"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty" minimum:"1" maximum:"60" doc:"Default 10"`
	MaxAttempts    int      `json:"max_attempts,omitempty" minimum:"1" maximum:"20" doc:"Default 8"`
}

// Delivery is one attempt series of one event to one webhook.
type Delivery struct {
	ID             string    `json:"id"`
	WebhookID      string    `json:"webhook_id"`
	EventID        string    `json:"event_id"`
	EventType      string    `json:"event_type"`
	Status         string    `json:"status" enum:"pending,succeeded,failed,dead" doc:"failed: will be tried again; dead: given up"`
	Attempts       int       `json:"attempts"`
	NextAttemptAt  time.Time `json:"next_attempt_at,omitzero" doc:"Only while pending or failed"`
	ResponseStatus int       `json:"response_status" doc:"HTTP status of the latest answer; 0: none"`
	DurationMS     int64     `json:"duration_ms"`
	LastError      string    `json:"last_error"`
	CreatedAt      time.Time `json:"created_at"`
	DeliveredAt    time.Time `json:"delivered_at,omitzero"`
}

// filterForm is what a filter added to a webhook may look like: "*", an event
// name, or the start of names followed by ".*". Stored filters of other forms
// are still matched, and may be kept.
var filterForm = regexp.MustCompile(`^(\*|[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*(\.\*)?)$`)

// Limits of go-x webhook, which takes over sending: what is saved now must
// still be accepted by it.
const (
	maxFilters   = 100
	maxFilterLen = 255 // bytes of a name, without its ".*"
	maxURLLen    = 2048
)

// Webhooks manages webhooks and delivers to them.
type Webhooks struct {
	st    *store.Store
	log   *slog.Logger
	types []EventType
	wake  chan struct{}
	// busy holds the deliveries being sent, so that the test button and the
	// deliverer never send the same one twice.
	busy sync.Map
}

// NewWebhooks returns the webhook service for events of the listed types.
func NewWebhooks(st *store.Store, types []EventType, log *slog.Logger) *Webhooks {
	return &Webhooks{st: st, log: log, types: types, wake: make(chan struct{}, 1)}
}

// Types lists the events a webhook can get.
func (w *Webhooks) Types() []EventType { return w.types }

// Wake makes the deliverer look for due deliveries now.
func (w *Webhooks) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

const webhookCols = `id, name, url, enabled, event_types, secret_hint, timeout_seconds, max_attempts, last_status,
	last_delivery_at, created_at, updated_at, version`

func scanWebhook(scan func(...any) error) (Webhook, error) {
	var h Webhook
	var types string
	var last, created, updated int64
	if err := scan(&h.ID, &h.Name, &h.URL, &h.Enabled, &types, &h.SecretHint, &h.TimeoutSeconds, &h.MaxAttempts, &h.LastStatus,
		&last, &created, &updated, &h.Version); err != nil {
		return h, err
	}
	if last > 0 {
		h.LastDeliveryAt = sqlitedb.FromMillis(last)
	}
	h.CreatedAt, h.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	return h, json.Unmarshal([]byte(types), &h.EventTypes)
}

// List returns every webhook.
func (w *Webhooks) List(ctx context.Context) ([]Webhook, error) {
	rows, err := w.st.Read().QueryContext(ctx, `SELECT `+webhookCols+` FROM webhooks ORDER BY name`)
	return store.Collect(rows, err, func(r *sql.Rows) (Webhook, error) { return scanWebhook(r.Scan) })
}

// Get reads a webhook.
func (w *Webhooks) Get(ctx context.Context, id string) (Webhook, error) {
	return getWebhook(ctx, w.st.Read(), id)
}

func getWebhook(ctx context.Context, q settings.Querier, id string) (Webhook, error) {
	h, err := scanWebhook(q.QueryRowContext(ctx, `SELECT `+webhookCols+` FROM webhooks WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return h, apperr.New(apperr.CodeNotFound, "no such webhook")
	}
	return h, err
}

// policy is the outbound network policy of webhooks.
func (w *Webhooks) policy(ctx context.Context, q settings.Querier) (netpolicy.Policy, error) {
	s, err := settings.Webhooks.Get(ctx, q)
	if err != nil {
		return netpolicy.Policy{}, err
	}
	var p netpolicy.Policy
	for _, n := range s.AllowedNetworks {
		if pre, err := netip.ParsePrefix(n); err == nil {
			p.AllowPrefixes = append(p.AllowPrefixes, pre)
		}
	}
	if s.AllowHTTP {
		p.AllowHTTP = func(string) bool { return true }
	}
	return p, nil
}

// validate checks and completes in. stored is the webhook as it is now, empty
// for a new one: its URL and filters are not held to rules added since it was
// saved, so that it can still be changed.
func (w *Webhooks) validate(ctx context.Context, q settings.Querier, in *WebhookInput, stored Webhook) error {
	pol, err := w.policy(ctx, q)
	if err != nil {
		return err
	}
	var v apperr.Validation
	in.Name = strings.TrimSpace(in.Name)
	v.Check(in.Name != "", "name", "must not be empty")
	u, err := url.Parse(in.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		v.Add("url", "must be an http(s) URL without credentials")
	} else if err := pol.CheckURL(u); err != nil {
		v.Add("url", "is not allowed: %v (see the webhooks settings)", err)
	} else if in.URL != stored.URL {
		v.Check(u.Fragment == "", "url", "must not have a fragment: remove the # and what follows it")
		v.Check(len(in.URL) <= maxURLLen, "url", "must be at most %d bytes", maxURLLen)
	}
	if in.EventTypes == nil {
		in.EventTypes = []string{}
	}
	filters := in.EventTypes
	if len(filters) > maxFilters {
		// Nothing more is said about them: each is compared with every stored
		// one while the write lock is held.
		v.Add("event_types", "has %d filters: use at most %d, for example user.* for many events", len(filters), maxFilters)
		filters = nil
	}
	for _, t := range filters {
		if slices.Contains(stored.EventTypes, t) {
			continue
		}
		if len(strings.TrimSuffix(t, ".*")) > maxFilterLen {
			v.Add("event_types", "a name of %d bytes is too long: use at most %d", len(strings.TrimSuffix(t, ".*")), maxFilterLen)
			continue
		}
		if !filterForm.MatchString(t) {
			v.Add("event_types", "%q is not allowed: use an event name such as user.created, the start of names followed by .* such as user.*, or * for every event", t)
			continue
		}
		v.Check(slices.ContainsFunc(w.types, func(k EventType) bool { return matches([]string{t}, k.Name) }), "event_types", "%q matches no event", t)
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 10
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 8
	}
	v.Check(in.TimeoutSeconds >= 1 && in.TimeoutSeconds <= 60, "timeout_seconds", "must be 1 to 60")
	v.Check(in.MaxAttempts >= 1 && in.MaxAttempts <= 20, "max_attempts", "must be 1 to 20")
	return v.Err()
}

func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func (w *Webhooks) sealSecret(id string) (secret string, sealed []byte, err error) {
	if secret, err = newSecret(); err != nil {
		return "", nil, err
	}
	sealed, err = w.st.Keys.Seal(store.KeySecret, secretContext(id), []byte(secret))
	return secret, sealed, err
}

func secretContext(id string) []byte { return []byte("webhook:" + id) }

func hint(secret string) string { return secret[len(secret)-4:] }

func taken(err error, name string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "a webhook named %q exists", name)
	}
	return err
}

func (w *Webhooks) record(ctx context.Context, tx *sqlitedb.Tx, action string, h Webhook) error {
	return w.st.Record(ctx, tx, store.Change{Kind: "webhook", Action: action, ID: h.ID, Name: h.Name, Version: h.Version,
		Details: map[string]any{"url": redactURL(h.URL), "enabled": h.Enabled, "event_types": h.EventTypes}})
}

// Create adds a webhook and returns its signing secret, shown only now.
func (w *Webhooks) Create(ctx context.Context, in WebhookInput) (h Webhook, secret string, err error) {
	if err := w.validate(ctx, w.st.Read(), &in, Webhook{}); err != nil {
		return h, "", err
	}
	id, err := ulid.NewPrefixed("whk")
	if err != nil {
		return h, "", err
	}
	secret, sealed, err := w.sealSecret(id)
	if err != nil {
		return h, "", err
	}
	types, err := json.Marshal(in.EventTypes)
	if err != nil {
		return h, "", err
	}
	err = w.st.Tx(ctx, "webhook.create", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO webhooks (id, name, url, enabled, event_types, secret, secret_hint, timeout_seconds,
			max_attempts, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.URL, in.Enabled, string(types), sealed, hint(secret), in.TimeoutSeconds, in.MaxAttempts, tx.NowMillis(), tx.NowMillis()); err != nil {
			return taken(err, in.Name)
		}
		if h, err = getWebhook(ctx, tx, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "create", h)
	})
	return h, secret, err
}

// redactURL keeps the origin and path of a URL for the audit log, not its
// query, which may hold a token.
func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}

// Update changes a webhook that check, which may be nil, accepts.
func (w *Webhooks) Update(ctx context.Context, id string, in WebhookInput, check func(Webhook) error) (h Webhook, err error) {
	err = w.st.Tx(ctx, "webhook.update", func(tx *sqlitedb.Tx) error {
		cur, err := getWebhook(ctx, tx, id)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		// Here, so that what was removed meanwhile does not count as stored.
		if err := w.validate(ctx, tx, &in, cur); err != nil {
			return err
		}
		types, err := json.Marshal(in.EventTypes)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET name = ?, url = ?, enabled = ?, event_types = ?, timeout_seconds = ?,
			max_attempts = ?, updated_at = ?, version = version + 1 WHERE id = ?`,
			in.Name, in.URL, in.Enabled, string(types), in.TimeoutSeconds, in.MaxAttempts, tx.NowMillis(), id); err != nil {
			return taken(err, in.Name)
		}
		if h, err = getWebhook(ctx, tx, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "update", h)
	})
	return h, err
}

// RotateSecret replaces the signing secret and returns the new one.
func (w *Webhooks) RotateSecret(ctx context.Context, id string) (h Webhook, secret string, err error) {
	secret, sealed, err := w.sealSecret(id)
	if err != nil {
		return h, "", err
	}
	err = w.st.Tx(ctx, "webhook.rotate_secret", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET secret = ?, secret_hint = ?, updated_at = ?, version = version + 1 WHERE id = ?`,
			sealed, hint(secret), tx.NowMillis(), id); err != nil {
			return err
		}
		if h, err = getWebhook(ctx, tx, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "rotate_secret", h)
	})
	return h, secret, err
}

// Delete removes a webhook and its deliveries.
func (w *Webhooks) Delete(ctx context.Context, id string) error {
	return w.st.Tx(ctx, "webhook.delete", func(tx *sqlitedb.Tx) error {
		h, err := getWebhook(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "delete", h)
	})
}

func insertDelivery(ctx context.Context, tx *sqlitedb.Tx, webhookID, eventID, name string, body []byte) (string, error) {
	id, err := ulid.NewPrefixed("whd")
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event_id, event_type, payload, status, next_attempt_at, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)`, id, webhookID, eventID, name, body, tx.NowMillis(), tx.NowMillis())
	return id, err
}

// Test sends a webhook.test event to one webhook and returns the result.
func (w *Webhooks) Test(ctx context.Context, webhookID string) (Delivery, error) {
	h, err := w.Get(ctx, webhookID)
	if err != nil {
		return Delivery{}, err
	}
	if !h.Enabled {
		return Delivery{}, apperr.New(apperr.CodeConflict, "the webhook is disabled")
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
	if err := w.st.Tx(ctx, "webhook.test", func(tx *sqlitedb.Tx) error {
		id, err = insertDelivery(ctx, tx, h.ID, eventID, testEvent, body)
		return err
	}); err != nil {
		return Delivery{}, err
	}
	if err := w.deliver(ctx, id); err != nil {
		return Delivery{}, err
	}
	return w.Delivery(ctx, id)
}

const deliveryCols = `id, webhook_id, event_id, event_type, status, attempts, next_attempt_at, response_status, duration_ms, last_error, created_at, delivered_at`

func scanDelivery(scan func(...any) error) (Delivery, error) {
	var d Delivery
	var next, created, delivered int64
	err := scan(&d.ID, &d.WebhookID, &d.EventID, &d.EventType, &d.Status, &d.Attempts, &next, &d.ResponseStatus, &d.DurationMS, &d.LastError,
		&created, &delivered)
	d.CreatedAt = sqlitedb.FromMillis(created)
	if d.Status == "pending" || d.Status == "failed" {
		d.NextAttemptAt = sqlitedb.FromMillis(next)
	}
	if delivered > 0 {
		d.DeliveredAt = sqlitedb.FromMillis(delivered)
	}
	return d, err
}

// Delivery reads one delivery.
func (w *Webhooks) Delivery(ctx context.Context, id string) (Delivery, error) {
	d, err := scanDelivery(w.st.Read().QueryRowContext(ctx, `SELECT `+deliveryCols+` FROM webhook_deliveries WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return d, apperr.New(apperr.CodeNotFound, "no such delivery")
	}
	return d, err
}

// DeliveryQuery selects deliveries, newest first.
type DeliveryQuery struct {
	WebhookID, Status string
	// BeforeAt and BeforeID are the position of the last delivery already
	// seen; zero: from the newest.
	BeforeAt int64
	BeforeID string
	Limit    int
}

// Deliveries lists deliveries, newest first.
func (w *Webhooks) Deliveries(ctx context.Context, q DeliveryQuery) ([]Delivery, error) {
	rows, err := w.st.Read().QueryContext(ctx, `SELECT `+deliveryCols+` FROM webhook_deliveries
		WHERE (?1 = '' OR webhook_id = ?1) AND (?2 = '' OR status = ?2) AND (?4 = '' OR (created_at, id) < (?3, ?4))
		ORDER BY created_at DESC, id DESC LIMIT ?5`, q.WebhookID, q.Status, q.BeforeAt, q.BeforeID, q.Limit)
	return store.Collect(rows, err, func(r *sql.Rows) (Delivery, error) { return scanDelivery(r.Scan) })
}

// Retry sends a delivery that failed or was given up again, now.
func (w *Webhooks) Retry(ctx context.Context, id string) (Delivery, error) {
	err := w.st.Tx(ctx, "webhook.retry", func(tx *sqlitedb.Tx) error {
		ok, err := store.Changed(ctx, tx, `UPDATE webhook_deliveries SET status = 'pending', attempts = 0, next_attempt_at = ?
			WHERE id = ? AND status IN ('failed', 'dead')`, tx.NowMillis(), id)
		if err != nil || ok {
			return err
		}
		if _, err := w.Delivery(ctx, id); err != nil {
			return err
		}
		return apperr.New(apperr.CodeConflict, "only a failed delivery can be sent again")
	})
	if err != nil {
		return Delivery{}, err
	}
	if err := w.deliver(ctx, id); err != nil {
		return Delivery{}, err
	}
	return w.Delivery(ctx, id)
}

// Sign returns the signature header for a body sent at t:
// t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>" with the secret>.
func Sign(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks a signature header, accepting timestamps within
// tolerance of now.
func Verify(secret, header string, body []byte, now time.Time, tolerance time.Duration) bool {
	var ts, sig string
	for p := range strings.SplitSeq(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return false
	}
	t := time.Unix(n, 0)
	if now.Sub(t) > tolerance || t.Sub(now) > tolerance {
		return false
	}
	want := Sign(secret, t, body)
	return hmac.Equal([]byte(want), []byte("t="+ts+",v1="+sig))
}

// Run delivers due deliveries until ctx ends.
func (w *Webhooks) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if err := w.Round(ctx); err != nil && ctx.Err() == nil {
			w.log.ErrorContext(ctx, "webhooks: deliver", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.wake:
		}
	}
}

// Round makes one attempt at every due delivery, a few at a time.
func (w *Webhooks) Round(ctx context.Context) error { return w.RoundAt(ctx, time.Now()) }

// RoundAt is Round with the deliveries due at now. Tests use it to reach a
// later attempt without waiting.
func (w *Webhooks) RoundAt(ctx context.Context, now time.Time) error {
	rows, err := w.st.Read().QueryContext(ctx, `SELECT id FROM webhook_deliveries WHERE status IN ('pending', 'failed') AND next_attempt_at <= ?
		ORDER BY next_attempt_at LIMIT 100`, now.UnixMilli())
	ids, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var id string
		err := r.Scan(&id)
		return id, err
	})
	if err != nil {
		return err
	}
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8) // one slow endpoint does not hold up the others
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := w.deliver(ctx, id); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// deliver makes one attempt and stores how it ended. A failed attempt is not
// an error of deliver.
func (w *Webhooks) deliver(ctx context.Context, id string) error {
	if _, busy := w.busy.LoadOrStore(id, true); busy {
		return nil
	}
	defer w.busy.Delete(id)
	// What an attempt did is stored whether or not whoever asked for it may
	// still make changes: the event may have arrived.
	ctx = store.Unconfirmed(ctx)
	var hookID, eventID, eventType, hookURL, state string
	var payload, sealed []byte
	var attempts, timeout, maxAttempts int
	var enabled bool
	err := w.st.Read().QueryRowContext(ctx, `SELECT d.webhook_id, d.event_id, d.event_type, d.payload, d.status, d.attempts, h.url, h.secret,
		h.timeout_seconds, h.max_attempts, h.enabled FROM webhook_deliveries d JOIN webhooks h ON h.id = d.webhook_id WHERE d.id = ?`, id).
		Scan(&hookID, &eventID, &eventType, &payload, &state, &attempts, &hookURL, &sealed, &timeout, &maxAttempts, &enabled)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state != "pending" && state != "failed" {
		return nil // removed, or sent by someone else since it was listed
	}
	if err != nil {
		return err
	}
	if !enabled {
		// Turned off after the delivery was queued: it is not sent later either.
		return w.st.Tx(ctx, "webhook.skip", func(tx *sqlitedb.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE webhook_deliveries SET status = 'dead', last_error = 'the webhook is disabled' WHERE id = ?`, id)
			return err
		})
	}
	secret, err := w.st.Keys.Open(store.KeySecret, secretContext(hookID), sealed)
	if err != nil {
		return fmt.Errorf("open the secret of webhook %s: %w", hookID, err)
	}
	pol, err := w.policy(ctx, w.st.Read())
	if err != nil {
		return err
	}
	start := time.Now()
	status, sendErr := post(ctx, pol, hookURL, time.Duration(timeout)*time.Second, payload, http.Header{
		"Content-Type": {"application/json"}, "User-Agent": {config.Name + "-webhooks"},
		headerEventID: {eventID}, headerEventType: {eventType}, headerDelivery: {id},
		HeaderSignature: {Sign(string(secret), start, payload)},
	})
	if ctx.Err() != nil {
		return ctx.Err() // stopping: the attempt does not count
	}
	attempts++
	return w.st.Tx(ctx, "webhook.delivery", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		next, delivered, result, last, msg := now, now, "succeeded", "ok", ""
		if sendErr != nil {
			delivered, result, last, msg = 0, "failed", "failing", sendErr.Error()
			if attempts >= maxAttempts {
				result = "dead"
			}
			next += min(time.Duration(1<<min(attempts, 12))*15*time.Second, 6*time.Hour).Milliseconds()
			if len(msg) > 300 {
				msg = strings.ToValidUTF8(msg[:300], "")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhook_deliveries SET status = ?, attempts = ?, response_status = ?, duration_ms = ?, last_error = ?,
			next_attempt_at = ?, delivered_at = ? WHERE id = ?`, result, attempts, status, time.Since(start).Milliseconds(), msg, next, delivered, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET last_status = ?, last_delivery_at = ? WHERE id = ?`, last, now, hookID); err != nil {
			return err
		}
		return w.st.Notify(ctx, tx, store.Change{Kind: "webhook", Action: "delivery", ID: hookID})
	})
}

func post(ctx context.Context, pol netpolicy.Policy, to string, timeout time.Duration, body []byte, header http.Header) (int, error) {
	u, err := url.Parse(to)
	if err != nil {
		return 0, err
	}
	if err := pol.CheckURL(u); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	for k, v := range header {
		req.Header.Set(k, v[0])
	}
	client := pol.Client(timeout) // a client of its own: the policy may have changed
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL, whose query may hold a token
		}
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("the endpoint answered %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}
