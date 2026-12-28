package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"

	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// The server of these tests may not publish the subject of the event
// "blocked", unlike those of users and settings.
const blockedID = "evt_blocked"

const blockedSubject = "evt." + config.Name + ".thing.created"

func eventURL(id, what string) string { return "/api/v1/pulse/events/" + id + "/" + what }

// restricted are credentials that may not publish the blocked subject.
func (p *pulseTest) restricted() string {
	p.t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		p.t.Fatal(err)
	}
	pub, _ := kp.PublicKey()
	uc := jwt.NewUserClaims(pub)
	uc.Tags.Add("pulse-client:app")
	uc.Pub.Deny.Add(blockedSubject)
	token, err := uc.Encode(p.account)
	if err != nil {
		p.t.Fatal(err)
	}
	seed, _ := kp.Seed()
	file, err := jwt.FormatUserConfig(token, seed)
	if err != nil {
		p.t.Fatal(err)
	}
	return string(file)
}

func (p *pulseTest) block() {
	p.t.Helper()
	if err := p.s.Store.DB.Tx(p.t.Context(), "test.queue", func(tx *sqlitedb.Tx) error {
		_, err := outbox.Enqueue(p.t.Context(), tx, outbox.Message{ID: blockedID, Subject: blockedSubject,
			Type: publish.TypeOf("thing.created"), Payload: []byte(`{"username":"hidden-content"}`),
			Headers: map[string]string{"ce-time": time.Now().UTC().Format(time.RFC3339Nano)}})
		return err
	}); err != nil {
		p.t.Fatal(err)
	}
	p.s.Pulse.Relay().Kick()
}

// retryNow makes the relay try the first event without its pause.
func (p *pulseTest) retryNow() {
	p.t.Helper()
	if _, err := p.s.Store.Write().ExecContext(p.t.Context(), `UPDATE event_outbox SET next_attempt_at = 1
WHERE published_at IS NULL AND dead_at IS NULL`); err != nil {
		p.t.Fatal(err)
	}
	p.s.Pulse.Relay().Kick()
}

// wantUsers expects the events of the users, in this order, among the attempts
// to send the blocked one.
func (p *pulseTest) wantUsers(names ...string) {
	p.t.Helper()
	for len(names) > 0 {
		select {
		case m := <-p.sent:
			if m.Subject == blockedSubject {
				continue
			}
			var data struct {
				Name     string `json:"name"`
				Username string `json:"username"`
			}
			if err := json.Unmarshal(m.Data, &data); err != nil || data.Username != names[0] && data.Name != names[0] {
				p.t.Fatalf("sent %s %s, want the event of %s", m.Subject, m.Data, names[0])
			}
			names = names[1:]
		case <-time.After(45 * time.Second):
			p.t.Fatalf("the events of %v were not sent: %+v", names, p.status())
		}
	}
}

func (p *pulseTest) refused() publish.PulseStatus {
	p.t.Helper()
	return p.until("the refusal", func(st publish.PulseStatus) bool { return st.Refused != nil })
}

// blocked is a server whose first waiting event Pulse refuses, with those of
// bob and carol behind it.
func blocked(t *testing.T) *pulseTest {
	t.Helper()
	p := newPulseTest(t)
	p.put(true, p.restricted())
	p.s.Work()
	p.state(publish.PulseConnected)
	p.block()
	p.event("bob")
	p.event("carol")
	p.refused()
	return p
}

func TestPulseGiveUp(t *testing.T) {
	p := blocked(t)
	st := p.refused()
	r := st.Refused
	if r.ID != blockedID || r.Subject != blockedSubject || r.Since.IsZero() || r.Error == "" ||
		st.Error != r.Error || st.LastError != r.Error || st.Pending != 3 || st.Dead != 0 {
		t.Fatalf("status of a refused event: %+v %+v", st, r)
	}
	if !strings.Contains(r.Error, "permissions violation") {
		t.Errorf("the error does not say why: %q", r.Error)
	}
	p.retryNow()
	if again := p.refused().Refused; !again.Since.Equal(r.Since) {
		t.Errorf("since moved from %s to %s", r.Since, again.Since)
	}

	reader := p.s.WithToken(p.admin.Token("settings:read"))
	reader.Want(http.StatusForbidden, "POST", eventURL(blockedID, "give-up"), nil, nil)
	p.s.Anonymous().Want(http.StatusUnauthorized, "POST", eventURL(blockedID, "give-up"), nil, nil)
	p.admin.Want(http.StatusConflict, "POST", eventURL("evt_unknown", "give-up"), nil, nil)
	var second string
	if err := p.s.Store.Read().QueryRowContext(t.Context(), `SELECT id FROM event_outbox WHERE id <> ?
AND published_at IS NULL ORDER BY created_at, rowid LIMIT 1`, blockedID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	p.admin.Want(http.StatusConflict, "POST", eventURL(second, "give-up"), nil, nil)
	p.admin.Want(http.StatusNotFound, "POST", eventURL(blockedID, "send-again"), nil, nil) // it waits

	// The entry of the audit log and the change are one.
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `CREATE TRIGGER no_give_up BEFORE INSERT ON audit_events
WHEN NEW.action = 'pulse_event.give_up' BEGIN SELECT RAISE(ABORT, 'full'); END`); err != nil {
		t.Fatal(err)
	}
	p.admin.Want(http.StatusInternalServerError, "POST", eventURL(blockedID, "give-up"), nil, nil)
	if st := p.refused(); st.Pending != 3 || st.Dead != 0 {
		t.Fatalf("after a give up that could not be recorded: %+v", st)
	}
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `DROP TRIGGER no_give_up`); err != nil {
		t.Fatal(err)
	}

	// Two administrators at once: one of them gives it up.
	admins := []*apptest.Client{p.admin, p.s.Admin()}
	codes := make([]int, len(admins))
	var wg sync.WaitGroup
	for i, c := range admins {
		wg.Go(func() {
			res := c.Do(context.Background(), "POST", eventURL(blockedID, "give-up"), nil, nil)
			_ = res.Body.Close()
			codes[i] = res.StatusCode
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusConflict}) {
		t.Fatalf("two at once: %v", codes)
	}

	p.wantUsers("bob", "carol")
	st = p.until("the queue to empty", func(st publish.PulseStatus) bool { return st.Pending == 0 })
	if st.State != publish.PulseConnected || st.Error != "" || st.LastError != "" || st.Refused != nil || st.Dead != 1 {
		t.Fatalf("after giving up: %+v", st)
	}
	p.quiet()

	var log list[struct {
		Action  string `json:"action"`
		Outcome string `json:"outcome"`
		Target  struct{ Kind, ID, Name string }
	}]
	p.admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=pulse_event.give_up", nil, &log)
	if len(log.Items) != 1 || log.Items[0].Target.ID != blockedID || log.Items[0].Target.Name != blockedSubject || log.Items[0].Outcome != "success" {
		t.Fatalf("audit log: %+v", log.Items)
	}
	var raw json.RawMessage
	p.admin.Want(http.StatusOK, "GET", "/api/v1/audit-events", nil, &raw)
	if strings.Contains(string(raw), "hidden-content") {
		t.Error("the audit log has the content of the event")
	}

	// Sent again, it is the first one and refused as before.
	reader.Want(http.StatusForbidden, "POST", eventURL(blockedID, "send-again"), nil, nil)
	p.admin.Want(http.StatusNotFound, "POST", eventURL("evt_unknown", "send-again"), nil, nil)
	// Two at once: one of them queues it. The writer is held so that both have
	// arrived before either writes.
	var asked sync.WaitGroup
	if err := p.s.Store.DB.Tx(t.Context(), "test.hold", func(*sqlitedb.Tx) error {
		for i, c := range admins {
			asked.Go(func() {
				res := c.Do(context.Background(), "POST", eventURL(blockedID, "send-again"), nil, nil)
				_ = res.Body.Close()
				codes[i] = res.StatusCode
			})
		}
		time.Sleep(500 * time.Millisecond)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	asked.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusNotFound}) {
		t.Fatalf("sent again twice at once: %v", codes)
	}
	if st := p.refused(); st.Refused.ID != blockedID || st.Pending != 1 || st.Dead != 0 {
		t.Fatalf("sent again: %+v", st)
	}
	p.put(true, p.creds())
	p.until("it to be sent", func(st publish.PulseStatus) bool { return st.Pending == 0 && st.Refused == nil })
	// Sent meanwhile.
	p.admin.Want(http.StatusConflict, "POST", eventURL(blockedID, "give-up"), nil, nil)
	p.admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=pulse_event.send_again", nil, &log)
	if len(log.Items) != 1 {
		t.Fatalf("audit log of sending again: %+v", log.Items)
	}
}

// postpone keeps the relay from trying the waiting events again.
func (p *pulseTest) postpone() {
	p.t.Helper()
	if _, err := p.s.Store.Write().ExecContext(p.t.Context(), `UPDATE event_outbox SET next_attempt_at = ?
WHERE published_at IS NULL AND dead_at IS NULL`, int64(1)<<62); err != nil {
		p.t.Fatal(err)
	}
}

// With nothing behind it, no later event clears what was noted about the one
// that is given up.
func TestPulseGiveUpOnlyEvent(t *testing.T) {
	p := newPulseTest(t)
	p.put(true, p.restricted())
	p.s.Work()
	p.state(publish.PulseConnected)
	p.block()
	before := p.refused().Refused.Since
	var st publish.PulseStatus
	p.admin.Want(http.StatusOK, "POST", eventURL(blockedID, "give-up"), nil, &st)
	if st.State != publish.PulseConnected || st.Error != "" || st.LastError != "" || st.Refused != nil {
		t.Fatalf("after giving up the only event: %+v", st)
	}
	p.admin.Want(http.StatusOK, "POST", eventURL(blockedID, "send-again"), nil, nil)
	if since := p.refused().Refused.Since; !since.After(before) {
		t.Errorf("since is %s: the refusals before giving up still count", since)
	}
}

// What one user was refused says nothing about another.
func TestPulseGiveUpAfterNewCredentials(t *testing.T) {
	p := blocked(t)
	p.postpone()
	p.put(true, p.restricted())
	st := p.until("the new connection", func(st publish.PulseStatus) bool { return st.State == publish.PulseConnected })
	if st.Refused != nil {
		t.Fatalf("with new credentials: %+v", st.Refused)
	}
	p.admin.Want(http.StatusServiceUnavailable, "POST", eventURL(blockedID, "give-up"), nil, nil)
}

// A refusal from before a lost connection is not offered after it.
func TestPulseGiveUpAfterLostConnection(t *testing.T) {
	p := blocked(t)
	p.postpone()
	p.link.down()
	p.until("the loss", func(st publish.PulseStatus) bool { return strings.Contains(st.Error, "is lost") })
	p.link.up()
	st := p.until("the connection", func(st publish.PulseStatus) bool {
		return st.State == publish.PulseConnected || strings.HasPrefix(st.Error, "nats: permissions violation")
	})
	if st.Refused != nil {
		t.Fatalf("after a lost connection: %+v", st.Refused)
	}
	p.admin.Want(http.StatusServiceUnavailable, "POST", eventURL(blockedID, "give-up"), nil, nil)
}

// An older event, such as one sent again, goes ahead of the refused one.
func TestPulseGiveUpNotFirstAnyMore(t *testing.T) {
	p := blocked(t)
	p.postpone()
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE event_outbox SET created_at = 1
WHERE id = (SELECT id FROM event_outbox WHERE id <> ? AND published_at IS NULL ORDER BY created_at, rowid LIMIT 1)`,
		blockedID); err != nil {
		t.Fatal(err)
	}
	if st := p.status(); st.Refused != nil {
		t.Fatalf("offered although another event is first: %+v", st.Refused)
	}
	p.admin.Want(http.StatusConflict, "POST", eventURL(blockedID, "give-up"), nil, nil)
}

// Silence is no refusal: the event stays, and the answer does not say that it
// is gone.
func TestPulseGiveUpUnreachable(t *testing.T) {
	p := blocked(t)
	release := p.link.hold()
	defer release()
	p.retryNow()
	time.Sleep(time.Second) // it is being sent now, and no answer comes
	start := time.Now()
	p.admin.Want(http.StatusServiceUnavailable, "POST", eventURL(blockedID, "give-up"), nil, nil)
	if took := time.Since(start); took < 2*time.Second {
		t.Errorf("answered after %s, without waiting for the attempt", took)
	}
	release()

	p.link.down()
	p.state(publish.PulseError)
	p.admin.Want(http.StatusServiceUnavailable, "POST", eventURL(blockedID, "give-up"), nil, nil)
	if st := p.status(); st.Refused != nil || st.Pending != 3 || st.Dead != 0 {
		t.Fatalf("without a connection: %+v", st)
	}
}

// What Pulse refused is not stored: after a restart it has to refuse again.
func TestPulseGiveUpAfterRestart(t *testing.T) {
	p := blocked(t)
	before := p.refused().Refused.Since
	p.s.Restart()
	p.admin.Want(http.StatusServiceUnavailable, "POST", eventURL(blockedID, "give-up"), nil, nil)
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE event_outbox SET next_attempt_at = 1
WHERE published_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	p.s.Work()
	if since := p.refused().Refused.Since; !since.After(before) {
		t.Errorf("since is %s, not after the restart", since)
	}
	p.admin.Want(http.StatusOK, "POST", eventURL(blockedID, "give-up"), nil, nil)
	p.wantUsers("bob", "carol")
	p.s.Restart()
	if st := p.status(); st.Dead != 1 || st.Pending != 0 {
		t.Fatalf("after another restart: %+v", st)
	}
}

// Pulse says so when no stream takes a subject and nothing else listens to it.
func TestPulseGiveUpWithoutStream(t *testing.T) {
	p := newPulseTest(t)
	if err := p.watch.Unsubscribe(); err != nil {
		t.Fatal(err)
	}
	js := p.jetStream()
	if _, err := js.UpdateStream(t.Context(), jetstream.StreamConfig{Name: pulse.DefaultStream,
		Subjects: []string{"evt.*.user.>", "evt.*.settings.>"}}); err != nil {
		t.Fatal(err)
	}
	p.put(true, p.creds())
	p.s.Work()
	p.state(publish.PulseConnected)
	p.block()
	p.event("bob")
	p.refused()
	p.admin.Want(http.StatusOK, "POST", eventURL(blockedID, "give-up"), nil, nil)
	p.until("the queue to empty", func(st publish.PulseStatus) bool { return st.Pending == 0 && st.Published == 1 })
}
