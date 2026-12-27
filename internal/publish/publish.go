// Package publish turns recorded changes into events for Pulse and webhooks.
// An event is written in the transaction of the change that caused it, to the
// outbox (relayed to Pulse) and to the deliveries of matching webhooks, so
// none is lost and none is sent for a change that rolled back.
//
// A module does not call this package to publish: it lists its event types,
// and every change recorded with store.Record whose name is listed goes out.
package publish

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// EventType documents one type of event.
type EventType struct {
	Name        string `json:"name" doc:"Name used in webhook filters, such as user.created"`
	Description string `json:"description"`
}

// testEvent is what the Test button of a webhook sends. It is never sent for
// anything else.
const testEvent = "webhook.test"

// TypeOf is the CloudEvents type of an event name, such as
// starter.user.created.v1.
func TypeOf(name string) string { return config.Name + "." + name + ".v1" }

// Envelope is the body of a webhook delivery: the CloudEvents attributes
// Pulse also sets, around the data.
type Envelope struct {
	ID          string    `json:"id"`
	Source      string    `json:"source"`
	Type        string    `json:"type"`
	Subject     string    `json:"subject"`
	Time        time.Time `json:"time"`
	SpecVersion string    `json:"specversion"`
	Data        any       `json:"data"`
}

// ref is the data of an event whose change brings none.
type ref struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Publisher writes events to the sinks that are set. Set them before use.
type Publisher struct {
	types map[string]bool
	// Relay is woken after a commit; nil: the pulse module is off.
	Relay *outbox.Relay
	// Webhooks gets deliveries; nil: the webhooks module is off.
	Webhooks *Webhooks
}

// NewPublisher returns a publisher of the listed events, listening to st.
func NewPublisher(st *store.Store, types []EventType) *Publisher {
	p := &Publisher{types: map[string]bool{}}
	for _, t := range types {
		p.types[t.Name] = true
	}
	st.OnRecord(p.recorded)
	return p
}

func subjectToken(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, strings.ToLower(s))
}

func (p *Publisher) recorded(ctx context.Context, tx *sqlitedb.Tx, c store.Change) error {
	name := c.EventName()
	if !p.types[name] || p.Relay == nil && p.Webhooks == nil {
		return nil
	}
	id, err := ulid.NewPrefixed("evt")
	if err != nil {
		return err
	}
	data := c.Event
	if data == nil {
		data = ref{ID: c.ID, Name: c.Name}
	}
	now := tx.Now().UTC()
	if p.Relay != nil {
		cfg, err := settings.Pulse.Get(ctx, tx)
		if err != nil {
			return err
		}
		if cfg.Enabled {
			payload, err := json.Marshal(data)
			if err != nil {
				return err
			}
			kind, action, _ := strings.Cut(name, ".")
			if _, err := outbox.Enqueue(ctx, tx, outbox.Message{
				ID: id, Subject: cfg.Prefix + "." + subjectToken(kind) + "." + subjectToken(action), Type: TypeOf(name), Payload: payload,
				Headers: map[string]string{"ce-time": now.Format(time.RFC3339Nano)},
			}); err != nil {
				return err
			}
			tx.AfterCommit(p.Relay.Kick)
		}
	}
	if p.Webhooks == nil {
		return nil
	}
	body, err := json.Marshal(Envelope{ID: id, Source: config.Name, Type: TypeOf(name), Subject: c.ID, Time: now, SpecVersion: "1.0", Data: data})
	if err != nil {
		return err
	}
	return p.Webhooks.queue(ctx, tx, id, name, body)
}
