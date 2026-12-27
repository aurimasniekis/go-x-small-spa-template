package publish

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/backoff"
	"github.com/aurimasniekis/go-x/natsoutbox"
	"github.com/aurimasniekis/go-x/outbox"
)

// fakeConn is a connection to a Pulse that answers err.
type fakeConn struct {
	up  bool
	err error
}

func (c *fakeConn) Connected() bool                               { return c.up }
func (c *fakeConn) Publish(context.Context, outbox.Message) error { return c.err }
func (c *fakeConn) Close()                                        {}

// An event is given up only when it is 7 days old and Pulse has refused it, or
// the ones before it, for 7 days without a break.
func TestPulseRefusalLimit(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	conn := &fakeConn{up: true}
	start := func() *Pulse {
		p := &Pulse{now: func() time.Time { return now }}
		var err error
		if p.sw, err = natsoutbox.NewSwitch(func(context.Context, target) (natsoutbox.Conn, error) { return conn, nil }); err != nil {
			t.Fatal(err)
		}
		if err := p.sw.Apply(t.Context(), target{}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := start()
	made := func(age time.Duration) outbox.Message {
		return outbox.Message{Headers: map[string]string{"ce-time": now.Add(-age).Format(time.RFC3339Nano)}}
	}
	refusal := errors.New("no stream")
	send := func(what string, age time.Duration, givenUp bool) {
		t.Helper()
		conn.err = refusal
		if err := (sender{p}).send(t.Context(), made(age)); backoff.IsPermanent(err) != givenUp || !errors.Is(err, refusal) {
			t.Errorf("%s: given up %v, want %v (%v)", what, !givenUp, givenUp, err)
		}
	}
	const day = 24 * time.Hour

	send("an old event at the first refusal", 30*day, false)
	now = now.Add(7*day - time.Second)
	send("refused just short of the limit", 30*day, false)
	now = now.Add(time.Second)
	send("a young event at the limit", 7*day-time.Second, false)
	send("an old event at the limit", 7*day, true)

	for name, pause := range map[string]func(){
		"an accepted event": func() {
			conn.err = nil
			if err := (sender{p}).send(t.Context(), made(0)); err != nil {
				t.Fatal(err)
			}
		},
		"a lost connection": func() {
			conn.up = false
			if err := (sender{p}).send(t.Context(), made(0)); !errors.Is(err, natsoutbox.ErrNotConnected) {
				t.Fatal(err)
			}
			conn.up = true
		},
		"a new connection": func() { p.set([32]byte{}) },
		"a restart":        func() { p = start() },
	} {
		p = start()
		send(name+": before it", 30*day, false)
		now = now.Add(8 * day)
		pause()
		send(name+": after it", 30*day, false)
	}
}
