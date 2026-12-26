package publish

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/nats.go"

	"github.com/aurimasniekis/go-x/outbox"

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
}

// Pulse publishes outbox messages to Pulse (outbox.Publisher). It connects
// on first use and again when the settings change.
type Pulse struct {
	st  *store.Store
	log *slog.Logger

	mu     sync.Mutex
	client *pulse.Client
	conf   string // JSON of the settings the client was made with
	state  string
	err    string
	since  time.Time
	relay  *outbox.Relay
}

// NewPulse returns the sink.
func NewPulse(st *store.Store, log *slog.Logger) *Pulse {
	return &Pulse{st: st, log: log, state: PulseDisabled}
}

// SetRelay lets Status read the outbox counts.
func (p *Pulse) SetRelay(r *outbox.Relay) { p.relay = r }

func (p *Pulse) setState(state, msg string) {
	if p.state != state || p.err != msg {
		p.since = time.Now()
	}
	p.state, p.err = state, msg
}

// ensure returns a connected client for the current settings.
func (p *Pulse) ensure(ctx context.Context) (*pulse.Client, error) {
	cfg, err := settings.Pulse.Get(ctx, p.st.Read())
	if err != nil {
		return nil, err
	}
	creds, err := settings.Pulse.Secret(ctx, p.st, "credentials")
	if err != nil {
		return nil, err
	}
	key, _ := json.Marshal([]any{cfg, creds})
	p.mu.Lock()
	defer p.mu.Unlock()
	if string(key) == p.conf && p.client != nil {
		return p.client, nil
	}
	if p.client != nil {
		p.client.Close()
		p.client = nil
	}
	p.conf = string(key)
	if !cfg.Enabled {
		p.setState(PulseDisabled, "")
		return nil, errors.New("pulse publishing is disabled")
	}
	p.setState(PulseConnecting, "")
	opts := []pulse.Option{pulse.WithSource(config.Name), pulse.WithName(config.Name),
		pulse.WithNATSOptions(nats.Timeout(10*time.Second), nats.MaxReconnects(-1))}
	if creds != "" {
		opts = append(opts, pulse.WithCreds([]byte(creds)))
	}
	if cfg.CA != "" {
		opts = append(opts, pulse.WithCA([]byte(cfg.CA)))
	}
	c, err := pulse.Connect(cfg.URL, opts...)
	if err != nil {
		p.setState(PulseError, err.Error())
		p.conf = "" // try again next time
		return nil, err
	}
	p.client = c
	p.setState(PulseConnected, "")
	p.log.Info("connected to Pulse", "url", cfg.URL)
	return c, nil
}

// Publish sends one outbox message (outbox.Publisher).
func (p *Pulse) Publish(ctx context.Context, m outbox.Message) error {
	c, err := p.ensure(ctx)
	if err != nil {
		return err
	}
	opts := []pulse.PublishOption{pulse.WithID(m.ID)}
	if t, err := time.Parse(time.RFC3339Nano, m.Headers["time"]); err == nil {
		opts = append(opts, pulse.WithTime(t))
	}
	_, err = c.Publish(ctx, m.Subject, m.Type, json.RawMessage(m.Payload), opts...)
	if err != nil {
		p.mu.Lock()
		p.setState(PulseError, err.Error())
		p.mu.Unlock()
		return err
	}
	p.mu.Lock()
	if p.state != PulseConnected {
		p.setState(PulseConnected, "")
	}
	p.mu.Unlock()
	return nil
}

// Reconfigured drops the connection so the next publish uses new settings,
// and wakes the relay.
func (p *Pulse) Reconfigured() {
	p.mu.Lock()
	p.conf = ""
	p.mu.Unlock()
	p.relay.Kick()
}

// Test connects with the current settings and publishes nothing.
func (p *Pulse) Test(ctx context.Context) (PulseStatus, error) {
	p.Reconfigured()
	_, _ = p.ensure(ctx) // the status says what went wrong
	return p.Status(ctx)
}

// Status reports the connection and the outbox.
func (p *Pulse) Status(ctx context.Context) (PulseStatus, error) {
	cfg, err := settings.Pulse.Get(ctx, p.st.Read())
	if err != nil {
		return PulseStatus{}, err
	}
	p.mu.Lock()
	s := PulseStatus{State: p.state, Error: p.err, Since: p.since, URL: cfg.URL}
	p.mu.Unlock()
	if !cfg.Enabled {
		s.State, s.Error = PulseDisabled, ""
	} else if s.State == PulseDisabled {
		s.State = PulseConnecting
	}
	creds, err := settings.Pulse.Secret(ctx, p.st, "credentials")
	if err != nil {
		return s, err
	}
	if creds != "" {
		s.ClientID, _ = pulse.ClientIDFromCreds([]byte(creds)) // checked when it was stored
	}
	st, err := p.relay.Status(ctx)
	if err != nil {
		return s, err
	}
	s.Pending, s.Published, s.Dead = st.Pending, st.Published, st.Dead
	if len(st.RecentFailures) > 0 {
		s.LastError = st.RecentFailures[0].LastError
	}
	return s, nil
}

// Close closes the connection.
func (p *Pulse) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		p.client.Close()
		p.client = nil
	}
}
