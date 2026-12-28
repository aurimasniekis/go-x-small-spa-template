package publish

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/backoff"
	"github.com/aurimasniekis/go-x/netpolicy"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/webhook"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Names of the headers of a delivery. The name, unlike the title, is always a
// valid one.
const (
	HeaderSignature = config.Name + "-Signature"
	headerPrefix    = config.Name + "-"
)

const (
	defaultTimeout  = 10 * time.Second
	defaultAttempts = 8
	// answerGrace is how much longer than its timeout a delivery that someone
	// waits for may take: others can be in front of it.
	answerGrace = 5 * time.Second
	// forever is longer than any delivery is kept: the retention settings say
	// when one goes, not the sender.
	forever = 100 * 365 * 24 * time.Hour
)

// Webhook is an outbound HTTP destination for events.
type Webhook struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	URL            string    `json:"url"`
	Enabled        bool      `json:"enabled"`
	EventTypes     []string  `json:"event_types" doc:"Event names, prefixes such as user.*, or *; empty: all"`
	SecretHint     string    `json:"secret_hint" doc:"Last characters of the signing secret"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	MaxAttempts    int       `json:"max_attempts"`
	Waiting        int64     `json:"waiting" doc:"Events waiting to be sent, or to be tried again. Those of a disabled webhook wait until it is enabled"`
	LastStatus     string    `json:"last_status" enum:",ok,failing" doc:"How the latest delivery ended; empty: none yet"`
	LastDeliveryAt time.Time `json:"last_delivery_at,omitzero"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Version        int64     `json:"version"`
	CreatedBy      *Creator  `json:"created_by" doc:"Who added it, with the name they had then; null: not known"`
	DisabledReason string    `json:"disabled_reason,omitempty" enum:"account_disabled,account_deleted" doc:"Why the server turned it off; left out otherwise. Turning it on clears it"`
}

// Creator is the account that added a webhook. Its name is kept with the
// webhook, so that it is still there when the account is deleted.
type Creator struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TransformSchema says in the API document that created_by can be null, which
// huma cannot tell from a pointer to an object.
func (Webhook) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	p := s.Properties["created_by"]
	s.Properties["created_by"] = &huma.Schema{Description: p.Description, AnyOf: []*huma.Schema{{Ref: p.Ref}, {Type: "null"}}}
	return s
}

// Why the server turned a webhook off.
const (
	reasonAccountDisabled = "account_disabled"
	reasonAccountDeleted  = "account_deleted"
)

// VersionOf is the ETag source: a delivery does not change what an edit is
// based on.
func (w Webhook) VersionOf() any { return w.Version }

// WebhookInput creates or changes a webhook.
type WebhookInput struct {
	Name           string   `json:"name" minLength:"1" maxLength:"100"`
	URL            string   `json:"url" maxLength:"2048" doc:"At most 2048 bytes, without a #fragment"`
	Enabled        bool     `json:"enabled"`
	EventTypes     []string `json:"event_types" maxItems:"100" doc:"Event names such as user.created, prefixes such as user.*, or * for all; empty: all. A change may keep names the webhook already has that no event has now"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty" minimum:"1" maximum:"60" doc:"Default 10"`
	MaxAttempts    int      `json:"max_attempts,omitempty" minimum:"1" maximum:"20" doc:"Default 8"`
}

// Delivery is one attempt series of one event to one webhook.
type Delivery struct {
	ID             string    `json:"id"`
	WebhookID      string    `json:"webhook_id"`
	EventID        string    `json:"event_id"`
	EventType      string    `json:"event_type"`
	Status         string    `json:"status" enum:"pending,succeeded,failed,dead" doc:"pending: not tried yet; failed: will be tried again; dead: given up"`
	Attempts       int       `json:"attempts"`
	NextAttemptAt  time.Time `json:"next_attempt_at,omitzero" doc:"Only while pending or failed"`
	ResponseStatus int       `json:"response_status" doc:"HTTP status of the latest answer; 0: none"`
	DurationMS     int64     `json:"duration_ms"`
	LastError      string    `json:"last_error"`
	CreatedAt      time.Time `json:"created_at"`
	DeliveredAt    time.Time `json:"delivered_at,omitzero"`

	sending bool // an attempt has begun and is not counted yet
}

// ended reports whether d will not be tried again by itself.
func (d Delivery) ended() bool { return d.Status == "succeeded" || d.Status == "dead" }

// filterForm is what a filter of a webhook may look like: "*", an event name,
// or the start of names followed by ".*".
var filterForm = regexp.MustCompile(`^(\*|[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*(\.\*)?)$`)

// Limits of go-x webhook, checked here to say which field is wrong.
const (
	maxFilters   = 100
	maxFilterLen = 255 // bytes of a name, without its ".*"
	maxURLLen    = 2048
)

// Webhooks manages webhooks. go-x webhook keeps their addresses, filters and
// secrets and sends the deliveries; the table webhooks has the rest.
type Webhooks struct {
	st    *store.Store
	types []EventType
	hooks *webhook.Hooks

	mu sync.Mutex
	// waiting are those who want to know when a delivery was tried.
	waiting map[string][]chan struct{}
}

// NewWebhooks returns the webhook service for events of the listed types.
func NewWebhooks(ctx context.Context, st *store.Store, types []EventType, log *slog.Logger) (*Webhooks, error) {
	if err := webhook.VerifySchema(ctx, st.Read()); err != nil {
		return nil, err
	}
	w := &Webhooks{st: st, types: types, waiting: map[string][]chan struct{}{}}
	var err error
	w.hooks, err = webhook.New(st.DB, sealer{st}, netpolicy.Policy{},
		// Asked at every attempt, so that changed settings hold for what already
		// waits. It must not use the write connection: a webhook is saved in a
		// transaction that holds it.
		webhook.WithNetworkPolicy(func(ctx context.Context) (netpolicy.Policy, error) { return policy(ctx, st.Read()) }),
		webhook.WithHeaderPrefix(headerPrefix), webhook.WithSignatureHeader(HeaderSignature),
		webhook.WithTimeout(defaultTimeout), webhook.WithMaxAttempts(defaultAttempts),
		webhook.WithBackoff(backoff.Policy{Base: 30 * time.Second, Max: 6 * time.Hour}), // doubling, not spread
		webhook.WithRetention(forever), webhook.WithAttemptHook(w.attempted), webhook.WithLogger(log))
	return w, err
}

// sealer seals the signing secrets. It binds them to the text they were always
// bound to instead of the module's, so that stored ones still open.
type sealer struct{ st *store.Store }

func secretContext(aad []byte) []byte {
	return []byte("webhook:" + strings.TrimPrefix(string(aad), string(webhook.SecretAAD(""))))
}

func (s sealer) Seal(aad, plaintext []byte) ([]byte, error) {
	return s.st.Keys.Seal(store.KeySecret, secretContext(aad), plaintext)
}

func (s sealer) Open(aad, sealed []byte) ([]byte, error) {
	return s.st.Keys.Open(store.KeySecret, secretContext(aad), sealed)
}

// attempted runs in the transaction that stores an attempt.
func (w *Webhooks) attempted(ctx context.Context, q webhook.TxQuerier, d webhook.Delivery, a webhook.Attempt) error {
	tx, ok := q.(*sqlitedb.Tx)
	if !ok {
		return fmt.Errorf("webhooks: a transaction of type %T", q)
	}
	status := "ok"
	if a.Error != "" {
		status = "failing"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET last_status = ?, last_delivery_at = ? WHERE id = ?`, status, tx.NowMillis(), d.EndpointID); err != nil {
		return err
	}
	tx.AfterCommit(func() { w.tell(d.ID) })
	return w.st.Notify(ctx, tx, store.Change{Kind: "webhook", Action: "delivery", ID: d.EndpointID})
}

// Types lists the events a webhook can get.
func (w *Webhooks) Types() []EventType { return w.types }

// Run sends deliveries until ctx ends.
func (w *Webhooks) Run(ctx context.Context) { _ = w.hooks.Run(ctx) } // it only says that ctx ended

const selectWebhooks = `SELECT w.id, w.name, e.url, e.disabled_at = 0, CASE WHEN w.every_event THEN '[]' ELSE e.events END, w.secret_hint,
	e.timeout_ms / 1000, e.max_attempts, (SELECT count(*) FROM webhook_deliveries d WHERE d.endpoint_id = e.id AND d.state = 'pending'),
	w.last_status, w.last_delivery_at, e.created_at, e.updated_at, e.version, w.created_by, w.created_by_name, w.disabled_reason FROM webhooks w JOIN webhook_endpoints e ON e.id = w.id`

func scanWebhook(scan func(...any) error) (Webhook, error) {
	var h Webhook
	var types string
	var by Creator
	var last, created, updated int64
	if err := scan(&h.ID, &h.Name, &h.URL, &h.Enabled, &types, &h.SecretHint, &h.TimeoutSeconds, &h.MaxAttempts, &h.Waiting, &h.LastStatus,
		&last, &created, &updated, &h.Version,
		&by.ID, &by.Name, &h.DisabledReason); err != nil {
		return h, err
	}
	if by.ID != "" {
		h.CreatedBy = &by
	}
	if last > 0 {
		h.LastDeliveryAt = sqlitedb.FromMillis(last)
	}
	h.CreatedAt, h.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	return h, json.Unmarshal([]byte(types), &h.EventTypes)
}

// List returns every webhook.
func (w *Webhooks) List(ctx context.Context) ([]Webhook, error) {
	rows, err := w.st.Read().QueryContext(ctx, selectWebhooks+` ORDER BY w.name`)
	return store.Collect(rows, err, func(r *sql.Rows) (Webhook, error) { return scanWebhook(r.Scan) })
}

// Get reads a webhook.
func (w *Webhooks) Get(ctx context.Context, id string) (Webhook, error) {
	return getWebhook(ctx, w.st.Read(), id)
}

func getWebhook(ctx context.Context, q settings.Querier, id string) (Webhook, error) {
	h, err := scanWebhook(q.QueryRowContext(ctx, selectWebhooks+` WHERE w.id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return h, apperr.New(apperr.CodeNotFound, "no such webhook")
	}
	return h, err
}

// policy is the outbound network policy of webhooks.
func policy(ctx context.Context, q settings.Querier) (netpolicy.Policy, error) {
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
// for a new one: its URL and filters are not checked again, so that it can still
// be changed and turned off when the settings or the events are others by now.
func (w *Webhooks) validate(ctx context.Context, q settings.Querier, in *WebhookInput, stored Webhook) error {
	pol, err := policy(ctx, q)
	if err != nil {
		return err
	}
	var v apperr.Validation
	in.Name = strings.TrimSpace(in.Name)
	v.Check(in.Name != "", "name", "must not be empty")
	// A webhook that is turned on again must be allowed to send.
	if changed := stored.ID == "" || in.URL != stored.URL; changed || in.Enabled && !stored.Enabled {
		u, err := url.Parse(in.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			v.Add("url", "must be an http(s) URL without credentials")
		} else if err := pol.CheckURL(u); err != nil {
			v.Add("url", "is not allowed: %v (see the webhooks settings)", err)
		} else if changed {
			v.Check(u.Fragment == "", "url", "must not have a fragment: remove the # and what follows it")
			v.Check(len(in.URL) <= maxURLLen, "url", "must be at most %d bytes", maxURLLen)
		}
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
		v.Check(slices.ContainsFunc(w.types, func(k EventType) bool { return matches(t, k.Name) }), "event_types", "%q matches no event", t)
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = int(defaultTimeout / time.Second)
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = defaultAttempts
	}
	v.Check(in.TimeoutSeconds >= 1 && in.TimeoutSeconds <= 60, "timeout_seconds", "must be 1 to 60")
	v.Check(in.MaxAttempts >= 1 && in.MaxAttempts <= 20, "max_attempts", "must be 1 to 20")
	return v.Err()
}

// matches reports whether the event name passes the filter.
func matches(filter, name string) bool {
	prefix, all := strings.CutSuffix(filter, "*")
	return filter == name || all && strings.HasPrefix(name, prefix)
}

// senderFilters are filters as go-x takes them, which wants at least one.
func senderFilters(filters []string) []string {
	if len(filters) == 0 {
		return []string{"*"}
	}
	return filters
}

func hint(secret string) string { return secret[len(secret)-4:] }

func taken(err error, name string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "a webhook named %q exists", name)
	}
	return err
}

// record writes the entry of a change or a sending, with more added to its
// details.
func (w *Webhooks) record(ctx context.Context, tx *sqlitedb.Tx, action string, h Webhook, more ...map[string]any) error {
	details := map[string]any{"url": redactURL(h.URL), "enabled": h.Enabled, "event_types": h.EventTypes}
	for _, m := range more {
		maps.Copy(details, m)
	}
	return w.st.Record(ctx, tx, store.Change{Kind: "webhook", Action: action, ID: h.ID, Name: h.Name, Version: h.Version, Details: details})
}

// Create adds a webhook and returns its signing secret, shown only now.
func (w *Webhooks) Create(ctx context.Context, in WebhookInput) (h Webhook, secret string, err error) {
	if err := w.validate(ctx, w.st.Read(), &in, Webhook{}); err != nil {
		return h, "", err
	}
	err = w.st.Tx(ctx, "webhook.create", func(tx *sqlitedb.Tx) error {
		e, s, err := w.hooks.CreateEndpoint(ctx, tx, webhook.EndpointInput{URL: in.URL, Events: senderFilters(in.EventTypes), Disabled: !in.Enabled,
			Timeout: time.Duration(in.TimeoutSeconds) * time.Second, MaxAttempts: in.MaxAttempts})
		if err != nil {
			return err
		}
		secret = s.Reveal()
		var by Creator
		if actor, ok := audit.ActorFrom(ctx); ok && actor.Kind == audit.KindUser {
			by = Creator{ID: actor.ID, Name: actor.Name}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO webhooks (id, name, secret_hint, every_event, created_by, created_by_name) VALUES (?, ?, ?, ?, ?, ?)`,
			e.ID, in.Name, hint(secret), len(in.EventTypes) == 0, by.ID, by.Name); err != nil {
			return taken(err, in.Name)
		}
		if h, err = getWebhook(ctx, tx, e.ID); err != nil {
			return err
		}
		return w.record(ctx, tx, "create", h)
	})
	return h, secret, err
}

// redactURL keeps only the scheme and host of an address for the audit log:
// a credential may be in its path, its query or its user info.
func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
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
		disabled, timeout := !in.Enabled, time.Duration(in.TimeoutSeconds)*time.Second
		change := webhook.EndpointUpdate{Events: senderFilters(in.EventTypes), Disabled: &disabled, Timeout: &timeout, MaxAttempts: &in.MaxAttempts}
		if in.URL != cur.URL {
			change.URL = &in.URL // an unchanged one is not checked again
		}
		if _, err := w.hooks.UpdateEndpoint(ctx, tx, id, change, cur.Version); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET name = ?, every_event = ?, disabled_reason = CASE WHEN ? THEN '' ELSE disabled_reason END WHERE id = ?`,
			in.Name, len(in.EventTypes) == 0, in.Enabled, id); err != nil {
			return taken(err, in.Name)
		}
		if h, err = getWebhook(ctx, tx, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "update", h)
	})
	return h, err
}

// RotateSecret replaces the signing secret and returns the new one. The old one
// stops signing at once.
func (w *Webhooks) RotateSecret(ctx context.Context, id string) (h Webhook, secret string, err error) {
	err = w.st.Tx(ctx, "webhook.rotate_secret", func(tx *sqlitedb.Tx) error {
		if _, err := getWebhook(ctx, tx, id); err != nil {
			return err
		}
		s, err := w.hooks.RotateSecret(ctx, tx, id, 0)
		if err != nil {
			return err
		}
		secret = s.Reveal()
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET secret_hint = ? WHERE id = ?`, hint(secret), id); err != nil {
			return err
		}
		if h, err = getWebhook(ctx, tx, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "rotate_secret", h)
	})
	if err != nil {
		return h, "", err
	}
	return h, secret, nil
}

// Delete removes a webhook and its deliveries.
func (w *Webhooks) Delete(ctx context.Context, id string) error {
	return w.st.Tx(ctx, "webhook.delete", func(tx *sqlitedb.Tx) error {
		h, err := getWebhook(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := w.hooks.DeleteEndpoint(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id); err != nil {
			return err
		}
		return w.record(ctx, tx, "delete", h)
	})
}

// AccountEnded turns off the webhooks that an account added, in the transaction
// that disables or deletes it, each with an audit entry that says why. Enabling
// the account again leaves them off.
func (w *Webhooks) AccountEnded(ctx context.Context, tx *sqlitedb.Tx, accountID string, deleted bool) error {
	reason := reasonAccountDisabled
	if deleted {
		reason = reasonAccountDeleted
	}
	// Those turned off when the account was disabled get the new reason when it
	// is deleted. Those a person turned off stay as they are.
	rows, err := tx.QueryContext(ctx, `SELECT w.id FROM webhooks w JOIN webhook_endpoints e ON e.id = w.id
		WHERE w.created_by = ? AND (e.disabled_at = 0 OR ? AND w.disabled_reason = ?) ORDER BY w.name`, accountID, deleted, reasonAccountDisabled)
	ids, err := store.Collect(rows, err, func(r *sql.Rows) (id string, err error) {
		err = r.Scan(&id)
		return id, err
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		// Not through go-x: it checks the whole webhook again, and a stored one
		// that it no longer accepts must not keep the account as it is.
		if _, err := tx.ExecContext(ctx, `UPDATE webhook_endpoints SET disabled_at = CASE disabled_at WHEN 0 THEN ?1 ELSE disabled_at END,
			updated_at = ?1, version = version + 1 WHERE id = ?2`, tx.NowMillis(), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET disabled_reason = ? WHERE id = ?`, reason, id); err != nil {
			return err
		}
		h, err := getWebhook(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := w.record(ctx, tx, "disable", h, map[string]any{"reason": reason, "account_id": accountID}); err != nil {
			return err
		}
	}
	return nil
}

// queue adds a delivery of an event for every webhook that wants it.
func (w *Webhooks) queue(ctx context.Context, tx *sqlitedb.Tx, eventID, name string, body []byte) error {
	_, err := w.hooks.Enqueue(ctx, tx, webhook.Event{ID: eventID, Type: name, Body: body})
	return err
}
