package publish

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/aurimasniekis/go-pulse/pkg/pulse/envelope"
	"github.com/aurimasniekis/go-pulse/pkg/pulse/pulseoutbox"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/aurimasniekis/go-x/backoff"
	"github.com/aurimasniekis/go-x/natsoutbox"
	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/redact"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Pulse connection states.
const (
	PulseDisabled   = "disabled"
	PulseConnecting = "connecting"
	PulseConnected  = "connected"
	PulseError      = "error"
)

// Time limits. Stopping the server waits for one publish and for the close of
// the connection, which together stay below its shutdown limit.
const (
	dialTimeout    = 10 * time.Second
	publishTimeout = 5 * time.Second
	drainTimeout   = time.Second
	// How long the publisher may wait for a connection; Run stops the relay,
	// and with it the wait, much sooner.
	relayTimeout = 30 * time.Second
	// Pauses between attempts to connect, and how often the worker looks
	// whether the connection is still up.
	firstPause = time.Second
	longPause  = 30 * time.Second
	lookEvery  = 250 * time.Millisecond
	// An event is given up when it is this old and Pulse has refused for this
	// long without a break.
	refusalLimit = 7 * 24 * time.Hour
)

const noCredentials = "no credentials are stored; events wait until they are added"

// PulseStatus is the state of the connection and the outbox.
type PulseStatus struct {
	State     string    `json:"state" enum:"disabled,connecting,connected,error"`
	Error     string    `json:"error,omitempty"`
	URL       string    `json:"url,omitempty"`
	ClientID  string    `json:"client_id,omitempty" doc:"Pulse client named by the credentials"`
	Since     time.Time `json:"since,omitzero"`
	Pending   int64     `json:"pending" doc:"Events waiting in the outbox"`
	Published int64     `json:"published"`
	Dead      int64     `json:"dead" doc:"Events given up after repeated failures"`
	LastError string    `json:"last_error,omitempty" doc:"Error of the latest failed publish"`
	// Refused is what GiveUp takes.
	Refused *PulseRefused `json:"refused,omitempty" doc:"The first waiting event, while Pulse is connected and refuses it. All later ones wait behind it"`
}

// PulseRefused is an event that Pulse refuses.
type PulseRefused struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	Error   string    `json:"error" doc:"Error of the latest attempt"`
	Since   time.Time `json:"since" doc:"First refusal of this event; starts anew after a restart or a lost connection"`
}

// target is what a connection is made with, and the prefix of the events.
type target struct {
	enabled        bool
	url, ca, creds string
	prefix         string // not part of the connection
}

// key tells connections apart without keeping the credentials.
func (t target) key() [sha256.Size]byte {
	b, _ := json.Marshal([]string{t.url, t.ca, t.creds})
	return sha256.Sum256(b)
}

// Pulse sends the events of the outbox to Pulse. Run connects with the stored
// settings and keeps at it; events wait while there is no connection.
type Pulse struct {
	st    *store.Store
	log   *slog.Logger
	relay *outbox.Relay
	sw    *natsoutbox.Switch[target]
	wake  chan struct{}
	now   func() time.Time
	// turn is held from reading the settings until they are applied, so that
	// older settings never replace newer ones.
	turn chan struct{}
	// again is held while an event is queued again.
	again sync.Mutex

	mu       sync.Mutex
	enabled  bool
	applied  [sha256.Size]byte // key of the connection in use
	applyErr string            // why the stored settings are not in use
	sendErr  string            // of the latest publish, if it failed
	sendID   string            // the event of that publish
	denied   string            // the latest permission violation the server reported
	head     *PulseRefused     // the event Pulse answered with a refusal; not stored
	state    string
	err      string
	since    time.Time
	// Since when every publish was refused; zero when the latest one was not,
	// or there was no connection since. Not stored: a restart counts afresh.
	refused time.Time
}

// NewPulse returns the sink with the relay that feeds it. Nothing connects
// before Run or Test.
func NewPulse(st *store.Store, log *slog.Logger) (*Pulse, error) {
	p := &Pulse{st: st, log: log, now: time.Now, state: PulseDisabled, wake: make(chan struct{}, 1), turn: make(chan struct{}, 1)}
	var err error
	if p.sw, err = natsoutbox.NewSwitch(p.dial); err != nil {
		return nil, err
	}
	// The relay's own limits are off. Its age limit counts from when an event
	// was made, so one that waited long would go at its first refusal, and its
	// attempt limit would be reached within hours. send decides instead.
	p.relay, err = outbox.NewRelay(st.Write(), sender{p}, outbox.WithLogger(log), outbox.WithTimeout(relayTimeout),
		outbox.WithMaxAge(math.MaxInt64), outbox.WithMaxAttempts(math.MaxInt32))
	return p, err
}

// Relay is the relay of the outbox, to wake and to count.
func (p *Pulse) Relay() *outbox.Relay { return p.relay }

func (p *Pulse) dial(ctx context.Context, t target) (natsoutbox.Conn, error) {
	opts := []pulse.Option{pulse.WithSource(config.Name), pulse.WithName(config.Name), pulse.WithNATSOptions(
		nats.Timeout(dialTimeout/2), nats.MaxReconnects(-1), nats.DrainTimeout(drainTimeout),
		// Without a handler nats.go prints to stderr.
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			// A publish that is not permitted gets no answer of its own.
			if errors.Is(err, nats.ErrPermissionViolation) {
				p.mu.Lock()
				p.denied = err.Error()
				p.mu.Unlock()
			}
			p.log.Warn("Pulse connection", "error", redact.New().Text(err.Error()))
		}))}
	if t.creds != "" {
		opts = append(opts, pulse.WithCreds([]byte(t.creds)))
	}
	if t.ca != "" {
		opts = append(opts, pulse.WithCA([]byte(t.ca)))
	}
	return pulseoutbox.Connect(ctx, t.url, opts...)
}

// sender is the relay's publisher.
type sender struct{ p *Pulse }

// Publish sends one outbox message. Without a connection it waits for one, or
// for the relay to stop: the event then stays as it was, with no attempt used.
func (s sender) Publish(ctx context.Context, m outbox.Message) error {
	// Events queued by earlier versions have their time in "time".
	if at, old := m.Headers["time"]; old {
		headers := maps.Clone(m.Headers)
		delete(headers, "time")
		if _, err := time.Parse(time.RFC3339Nano, at); err == nil {
			headers["ce-time"] = at
		}
		m.Headers = headers
	}
	for {
		if s.p.sw.Status().State == natsoutbox.StateConnected {
			err := s.send(ctx, m)
			if !errors.Is(err, natsoutbox.ErrNotConnected) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lookEvery):
		}
	}
}

// send finishes and records a publish that has begun also when the relay
// stops, so that the event is not sent twice.
func (s sender) send(ctx context.Context, m outbox.Message) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
	defer cancel()
	s.p.mu.Lock()
	s.p.denied = ""
	s.p.mu.Unlock()
	err := s.p.sw.Publish(ctx, m)
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	// A publish that is not permitted only times out; the server's report says
	// why.
	if err != nil && denies(s.p.denied, m.Subject) {
		err = fmt.Errorf("%s: %w", s.p.denied, err)
	}
	// An event whose subject is not valid says nothing about the connection or
	// the settings as they are now. A stored prefix that is wrong is named by
	// Status.
	if s.p.sendErr, s.p.sendID = "", m.ID; err != nil && envelope.ValidateSubject(m.Subject) == nil {
		s.p.sendErr = cut(err.Error())
	}
	if err == nil || errors.Is(err, natsoutbox.ErrNotConnected) || natsoutbox.IsPermanent(err) {
		s.p.refused, s.p.head = time.Time{}, nil
		return err
	}
	now := s.p.now()
	if s.p.refused.IsZero() {
		s.p.refused = now
	}
	made, perr := time.Parse(time.RFC3339Nano, m.Headers["ce-time"])
	if perr == nil && now.Sub(made) >= refusalLimit && now.Sub(s.p.refused) >= refusalLimit {
		s.p.head = nil
		return backoff.Permanent(err) // the relay gives the event up
	}
	switch {
	case !answered(err, s.p.denied, m.Subject):
		s.p.head = nil
	case s.p.head == nil || s.p.head.ID != m.ID:
		s.p.head = &PulseRefused{ID: m.ID, Subject: m.Subject, Error: s.p.sendErr, Since: now}
	default:
		s.p.head.Error = s.p.sendErr
	}
	return err
}

// answered says whether Pulse itself refused the publish. Silence does not: a
// Pulse that is out of reach looks the same.
func answered(err error, denied, subject string) bool {
	var api *jetstream.APIError
	return errors.Is(err, jetstream.ErrNoStreamResponse) || errors.As(err, &api) || denies(denied, subject)
}

// denies says whether a permission violation is about publishing this subject.
func denies(violation, subject string) bool {
	return strings.Contains(violation, `Publish to "`+subject+`"`)
}

// cut shortens an error as the outbox does before it stores one, so that the
// status has the same text wherever it shows it.
func cut(s string) string {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	if len(s) <= 500 {
		return s
	}
	n := 500
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (p *Pulse) target(ctx context.Context) (target, error) {
	cfg, err := settings.Pulse.AsStored(ctx, p.st.Read())
	if err != nil {
		return target{}, err
	}
	creds, err := settings.Pulse.Secret(ctx, p.st, "credentials")
	return target{enabled: cfg.Enabled, url: cfg.URL, ca: cfg.CA, creds: creds, prefix: cfg.Prefix}, err
}

// apply brings the connection in line with the stored settings. again connects
// anew also when a connection with these settings is up. When new settings do
// not work, the connection in use stays; turning Pulse off and removing the
// credentials drop it.
func (p *Pulse) apply(ctx context.Context, again bool) error {
	select {
	case p.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.turn }()
	t, err := p.target(ctx)
	if err != nil {
		return fmt.Errorf("read the Pulse settings: %w", err)
	}
	p.mu.Lock()
	p.enabled = t.enabled
	same := p.applied == t.key()
	p.mu.Unlock()
	up := p.sw.Status().State == natsoutbox.StateConnected
	if !t.enabled {
		p.sw.Disable()
		p.set([sha256.Size]byte{})
		return nil
	}
	if t.creds == "" {
		p.sw.Disable()
		p.failed(noCredentials)
		return nil
	}
	if same && up && !again {
		p.mu.Lock()
		p.applyErr = ""
		p.mu.Unlock()
		return nil
	}
	dial, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	err = p.sw.Apply(dial, t)
	switch {
	case ctx.Err() != nil: // stopping
		return ctx.Err()
	case err != nil:
		p.failed(err.Error())
	default:
		p.set(t.key())
		// As it may be shown.
		shown, err := settings.Pulse.Get(ctx, p.st.Read())
		if err != nil {
			return fmt.Errorf("read the Pulse settings: %w", err)
		}
		p.log.Info("connected to Pulse", "url", shown.URL)
	}
	return nil
}

// failed notes why the stored settings are not in use, and logs it when that
// is news.
func (p *Pulse) failed(why string) {
	p.mu.Lock()
	news := p.applyErr != why
	p.applyErr = why
	p.mu.Unlock()
	if news {
		p.log.Warn("cannot connect to Pulse", "error", why)
	}
}

// disconnected ends a run of refusals.
func (p *Pulse) disconnected() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refused, p.head = time.Time{}, nil
}

// set notes a new connection, or none.
func (p *Pulse) set(applied [sha256.Size]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// What another server or user was refused says nothing. A connection test
	// keeps it: the next attempt can be minutes away.
	if p.applied != applied {
		p.head = nil
	}
	p.applied, p.applyErr, p.sendErr, p.refused = applied, "", "", time.Time{}
}

// Run connects to Pulse and sends the waiting events until ctx ends. The relay
// runs only while a connection is up, so that waiting events use up no
// attempts.
func (p *Pulse) Run(ctx context.Context) {
	var stop func() // of the relay; nil while it does not run
	halt := func() {
		if stop != nil {
			stop()
			stop = nil
		}
	}
	defer halt()
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	pause, due := firstPause, time.Time{}
	changed := true
	for ctx.Err() == nil {
		up := p.sw.Status().State == natsoutbox.StateConnected
		p.mu.Lock()
		wanted := p.enabled && (!up || p.applyErr != "")
		p.mu.Unlock()
		// Stopped before connecting: nothing is to be sent while the connection
		// changes.
		if changed || !up {
			halt()
		}
		switch {
		case changed:
			pause = firstPause
		case !wanted:
			pause, due = firstPause, time.Now().Add(firstPause)
		}
		if changed || wanted && !time.Now().Before(due) {
			if err := p.apply(ctx, false); err != nil && ctx.Err() == nil {
				p.log.Error("apply the Pulse settings", "error", err)
				p.mu.Lock()
				p.enabled, p.applyErr = true, "cannot read the Pulse settings; see the server log"
				p.mu.Unlock()
			}
			due = time.Now().Add(pause)
			pause = min(2*pause, longPause)
		}
		up = p.sw.Status().State == natsoutbox.StateConnected
		switch {
		case !up:
			halt()
			p.disconnected()
		case stop == nil && ctx.Err() == nil:
			stop = p.startRelay(ctx)
		}
		p.current() // notes when the state changed
		changed = false
		select {
		case <-ctx.Done():
		case <-p.wake:
			changed = true
		case <-look.C:
		}
	}
}

func (p *Pulse) startRelay(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = p.relay.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// Reconfigured makes Run use the settings as they are now.
func (p *Pulse) Reconfigured() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Test connects anew with the current settings and publishes nothing.
func (p *Pulse) Test(ctx context.Context) (PulseStatus, error) {
	// Not canceled with the request: a caller who leaves must not look like a
	// Pulse that fails.
	// Longer than one dial, so that a dial that runs out of time is recorded.
	dial, cancel := context.WithTimeout(context.WithoutCancel(ctx), dialTimeout+time.Second)
	defer cancel()
	if err := p.apply(dial, true); err != nil && dial.Err() == nil {
		return PulseStatus{}, err
	}
	p.Reconfigured()
	return p.Status(ctx)
}

// current is the state of the connection and why it is an error.
func (p *Pulse) current() (state, msg string, since time.Time) {
	sw := p.sw.Status().State
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !p.enabled:
		state = PulseDisabled
	case p.applyErr != "":
		state, msg = PulseError, p.applyErr
		if sw == natsoutbox.StateConnected {
			msg += "; events are still sent over the earlier connection"
		}
	case sw == natsoutbox.StateConnected && p.sendErr != "":
		state, msg = PulseError, p.sendErr
	case sw == natsoutbox.StateConnected:
		state = PulseConnected
	case sw == natsoutbox.StateDisconnected:
		state, msg = PulseError, "the connection to Pulse is lost; events wait until it is back"
	default:
		state = PulseConnecting
	}
	if state != p.state || msg != p.err {
		p.state, p.err, p.since = state, msg, time.Now()
	}
	return p.state, p.err, p.since
}

// Status reports the connection and the outbox.
func (p *Pulse) Status(ctx context.Context) (PulseStatus, error) {
	t, err := p.target(ctx)
	if err != nil {
		return PulseStatus{}, err
	}
	shown, err := settings.Pulse.Get(ctx, p.st.Read())
	if err != nil {
		return PulseStatus{}, err
	}
	s := PulseStatus{URL: shown.URL}
	s.State, s.Error, s.Since = p.current()
	switch {
	case !t.enabled:
		s.State, s.Error = PulseDisabled, ""
	case !settings.ValidPrefix(t.prefix):
		// Stored by an earlier version; saving refuses it.
		s.State, s.Error = PulseError, fmt.Sprintf("the subject prefix %q is not valid, so events are given up: save one such as evt.%s", t.prefix, config.Name)
	case s.State == PulseDisabled:
		s.State = PulseConnecting // saved, not applied yet
	}
	if t.creds != "" {
		s.ClientID, _ = pulse.ClientIDFromCreds([]byte(t.creds)) // checked when it was stored
	}
	st, err := p.relay.Status(ctx)
	if err != nil {
		return s, err
	}
	s.Pending, s.Published, s.Dead = st.Pending, st.Published, st.Dead
	for _, f := range st.RecentFailures {
		if envelope.ValidateSubject(f.Subject) == nil { // as in send
			s.LastError = f.LastError
			break
		}
	}
	if s.State != PulseDisabled && settings.ValidPrefix(t.prefix) {
		r := p.refusedNow()
		if r == nil {
			return s, nil
		}
		// Another event can have gone ahead, such as one sent again.
		first, err := p.first(ctx)
		if err != nil {
			return s, err
		}
		if first == r.ID {
			s.Refused = r
		}
	}
	return s, nil
}

// refusedNow is the event that Pulse refuses on the connection that is up, or
// nil.
func (p *Pulse) refusedNow() *PulseRefused {
	if p.sw.Status().State != natsoutbox.StateConnected {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled || p.head == nil {
		return nil
	}
	r := *p.head
	return &r
}

// Close closes the connection for good. Stop Run first.
func (p *Pulse) Close() { p.sw.Close() }
