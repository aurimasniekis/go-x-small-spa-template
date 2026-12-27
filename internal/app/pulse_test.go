package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"

	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// link is the network between the server and Pulse, which a test can cut.
type link struct {
	t        *testing.T
	to, addr string

	mu    sync.Mutex
	l     net.Listener
	conns []net.Conn
	// held, while not nil, keeps back what Pulse answers until it is closed.
	held chan struct{}
}

func newLink(t *testing.T, ns *server.Server) *link {
	t.Helper()
	l := &link{t: t, to: ns.Addr().String(), addr: "127.0.0.1:0"}
	l.up()
	t.Cleanup(l.down)
	return l
}

func (l *link) url() string { return "nats://" + l.addr }

func (l *link) up() {
	l.t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", l.addr)
	if err != nil {
		l.t.Fatal(err)
	}
	l.mu.Lock()
	l.l, l.addr = ln, ln.Addr().String()
	l.mu.Unlock()
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", l.to)
			if err != nil {
				_ = in.Close()
				continue
			}
			l.mu.Lock()
			l.conns = append(l.conns, in, out)
			l.mu.Unlock()
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go l.answer(in, out)
		}
	}()
}

func (l *link) answer(in io.WriteCloser, out io.Reader) {
	defer func() { _ = in.Close() }()
	buf := make([]byte, 32<<10)
	for {
		n, err := out.Read(buf)
		l.mu.Lock()
		held := l.held
		l.mu.Unlock()
		if held != nil {
			<-held
		}
		if _, werr := in.Write(buf[:n]); err != nil || werr != nil {
			return
		}
	}
}

func (l *link) hold() (release func()) {
	held := make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = held
	return sync.OnceFunc(func() {
		l.mu.Lock()
		l.held = nil
		l.mu.Unlock()
		close(held)
	})
}

func (l *link) down() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.l != nil {
		_ = l.l.Close()
	}
	for _, c := range l.conns {
		_ = c.Close()
	}
	l.conns = nil
}

// pulseTest is a server with Pulse behind a link, and every message that was
// sent to Pulse, repeats that Pulse drops included.
type pulseTest struct {
	t       *testing.T
	s       *apptest.Server
	admin   *apptest.Client
	ns      *server.Server
	account nkeys.KeyPair
	link    *link
	sent    chan *nats.Msg
}

func newPulseTest(t *testing.T) *pulseTest {
	t.Helper()
	p := &pulseTest{t: t, s: apptest.New(t), sent: make(chan *nats.Msg, 64)}
	p.ns, p.account = natsServer(t)
	p.link = newLink(t, p.ns)
	p.admin = p.s.Admin()
	watcher := []byte(creds(t, p.account, "watcher"))
	token, _ := jwt.ParseDecoratedJWT(watcher)
	kp, _ := jwt.ParseDecoratedNKey(watcher)
	seed, _ := kp.Seed()
	nc, err := nats.Connect(p.ns.ClientURL(), nats.UserJWTAndSeed(token, string(seed)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	if _, err := nc.ChanSubscribe("evt.>", p.sent); err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *pulseTest) put(enabled bool, creds string) {
	p.t.Helper()
	p.admin.Put(http.StatusOK, "/api/v1/settings/pulse", map[string]any{
		"enabled": enabled, "url": p.link.url(), "prefix": "evt." + config.Name, "credentials": creds,
	}, nil)
}

func (p *pulseTest) creds() string { return creds(p.t, p.account, "app") }

func (p *pulseTest) status() (st publish.PulseStatus) {
	p.t.Helper()
	p.admin.Want(http.StatusOK, "GET", "/api/v1/pulse/status", nil, &st)
	return st
}

func (p *pulseTest) until(what string, ok func(publish.PulseStatus) bool) publish.PulseStatus {
	p.t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for {
		st := p.status()
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("waited for %s: %+v", what, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p *pulseTest) state(state string) {
	p.t.Helper()
	p.until(state, func(st publish.PulseStatus) bool { return st.State == state })
}

// event makes a change whose event names the new user.
func (p *pulseTest) event(name string) {
	p.t.Helper()
	p.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(name, "viewer"), nil)
}

// wantSent expects one send for each name, in this order, and no other.
func (p *pulseTest) wantSent(names ...string) {
	p.t.Helper()
	for _, name := range names {
		select {
		case m := <-p.sent:
			var data struct {
				Name     string `json:"name"`
				Username string `json:"username"`
			}
			if err := json.Unmarshal(m.Data, &data); err != nil || data.Username != name && data.Name != name {
				p.t.Fatalf("sent %s %s, want the event of %s", m.Subject, m.Data, name)
			}
		case <-time.After(45 * time.Second):
			p.t.Fatalf("the event of %s was not sent: %+v", name, p.status())
		}
	}
	p.quiet()
}

func (p *pulseTest) quiet() {
	p.t.Helper()
	select {
	case m := <-p.sent:
		p.t.Fatalf("sent once too often: %s %v %s", m.Subject, m.Header, m.Data)
	case <-time.After(time.Second):
	}
}

// connections are the public keys of the users the server connected as.
func (p *pulseTest) connections() []string {
	p.t.Helper()
	z, err := p.ns.Connz(&server.ConnzOptions{Username: true})
	if err != nil {
		p.t.Fatal(err)
	}
	keys := []string{}
	for _, c := range z.Conns {
		if c.Name == config.Name {
			keys = append(keys, c.AuthorizedUser)
		}
	}
	return keys
}

func (p *pulseTest) wantConnectedAs(creds string) {
	p.t.Helper()
	kp, err := jwt.ParseDecoratedNKey([]byte(creds))
	if err != nil {
		p.t.Fatal(err)
	}
	want, _ := kp.PublicKey()
	deadline := time.Now().Add(20 * time.Second)
	for got := p.connections(); len(got) != 1 || got[0] != want; got = p.connections() {
		if time.Now().After(deadline) {
			p.t.Fatalf("connected as %v, want %s", got, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPulseDownAtStartAndAway(t *testing.T) {
	p := newPulseTest(t)
	p.link.down()
	p.put(true, p.creds())
	p.event("bob")
	p.s.Work()
	p.state(publish.PulseError)
	// Longer than the first pauses, so more than one attempt has failed.
	time.Sleep(3 * time.Second)
	if st := p.status(); st.Pending != 1 || st.LastError != "" {
		t.Fatalf("the event used up an attempt while Pulse was down: %+v", st)
	}
	p.link.up()
	p.wantSent("bob")
	p.state(publish.PulseConnected)

	// Away and back.
	p.link.down()
	p.state(publish.PulseError)
	p.event("carol")
	p.event("dave")
	time.Sleep(2 * time.Second)
	if st := p.status(); st.Pending != 2 || st.LastError != "" {
		t.Fatalf("while Pulse is away: %+v", st)
	}
	p.link.up()
	p.wantSent("carol", "dave")
	if st := p.until("nothing to wait", func(st publish.PulseStatus) bool { return st.Pending == 0 }); st.Dead != 0 || st.Published != 3 {
		t.Errorf("after all: %+v", st)
	}
}

func TestPulseCredentials(t *testing.T) {
	p := newPulseTest(t)
	p.s.Work()
	// Signed by an account Pulse does not know.
	stranger, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	wrong := creds(t, stranger, "app")
	p.put(true, wrong)
	p.event("bob")
	var st publish.PulseStatus
	p.admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, &st)
	if st.State != publish.PulseError || !strings.Contains(st.Error, "Authorization") || st.Pending != 1 {
		t.Fatalf("wrong credentials: %+v", st)
	}
	p.quiet()

	first := p.creds()
	p.put(true, first)
	p.wantSent("bob")
	p.state(publish.PulseConnected)
	p.wantConnectedAs(first)

	// New credentials replace the connection.
	second := p.creds()
	p.put(true, second)
	p.wantConnectedAs(second)

	// Ones that do not work leave it in use.
	p.put(true, wrong)
	st = p.until("the refusal", func(st publish.PulseStatus) bool { return st.State == publish.PulseError })
	if !strings.Contains(st.Error, "earlier connection") {
		t.Errorf("status: %+v", st)
	}
	p.wantConnectedAs(second)
	p.event("carol")
	p.wantSent("carol")

	// Turning Pulse off disconnects, also then.
	p.put(false, "")
	p.state(publish.PulseDisabled)
	deadline := time.Now().Add(20 * time.Second)
	for len(p.connections()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("still connected after Pulse was turned off")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// No credential shows up anywhere.
	shown := p.s.Logs()
	for _, path := range []string{"/api/v1/pulse/status", "/api/v1/settings/pulse", "/api/v1/audit-events?limit=200", "/api/v1/health"} {
		res := p.admin.Do(t.Context(), "GET", path, nil, nil)
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		shown += string(b)
	}
	for _, c := range []string{wrong, first, second} {
		token, _ := jwt.ParseDecoratedJWT([]byte(c))
		kp, _ := jwt.ParseDecoratedNKey([]byte(c))
		seed, _ := kp.Seed()
		if strings.Contains(shown, token) || strings.Contains(shown, string(seed)) {
			t.Error("a credential is shown")
		}
	}
}

func TestPulseOffAndOn(t *testing.T) {
	p := newPulseTest(t)
	p.s.Work()
	p.put(true, p.creds())
	p.state(publish.PulseConnected)
	p.link.down()
	p.state(publish.PulseError)
	p.event("bob") // waits
	p.put(false, "")
	p.state(publish.PulseDisabled)
	p.event("carol") // not published while Pulse is off
	p.link.up()
	p.quiet()
	if st := p.status(); st.Pending != 1 || st.LastError != "" {
		t.Fatalf("while off: %+v", st)
	}
	p.put(true, "")
	p.wantSent("bob")
}

// An event queued by an earlier version has its time in the header "time".
func TestPulseEventOfEarlierVersion(t *testing.T) {
	p := newPulseTest(t)
	subject, typ := "evt."+config.Name+".user.created", publish.TypeOf("user.created")
	if err := p.s.Store.DB.Tx(t.Context(), "test.queue", func(tx *sqlitedb.Tx) error {
		_, err := outbox.Enqueue(t.Context(), tx, outbox.Message{ID: "evt_01earlier", Subject: subject, Type: typ,
			Payload: []byte(`{"username":"old"}`), Headers: map[string]string{"time": "2026-01-02T03:04:05.123456789Z"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p.put(true, p.creds())
	p.s.Work()
	select {
	case m := <-p.sent:
		for name, want := range map[string]string{"ce-time": "2026-01-02T03:04:05.123456789Z", "Nats-Msg-Id": "evt_01earlier",
			"ce-type": typ, "ce-source": config.Name, "content-type": "application/json", "time": ""} {
			if got := m.Header.Get(name); got != want {
				t.Errorf("header %s: %q, want %q", name, got, want)
			}
		}
		if m.Subject != subject || string(m.Data) != `{"username":"old"}` {
			t.Errorf("sent %s %s", m.Subject, m.Data)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("not sent")
	}
	p.quiet()
}

// What Pulse refuses for now stays, however often it was tried; what it can
// never take is given up at once.
func TestPulseRefusedEvents(t *testing.T) {
	p := newPulseTest(t)
	admin := []byte(creds(t, p.account, "admin"))
	token, _ := jwt.ParseDecoratedJWT(admin)
	kp, _ := jwt.ParseDecoratedNKey(admin)
	seed, _ := kp.Seed()
	nc, err := nats.Connect(p.ns.ClientURL(), nats.UserJWTAndSeed(token, string(seed)))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if err := js.DeleteStream(t.Context(), pulse.DefaultStream); err != nil {
		t.Fatal(err)
	}
	p.put(true, p.creds())
	p.event("bob")
	// Far past the 50 attempts after which go-x gives up unless told otherwise.
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE event_outbox SET attempts = 100`); err != nil {
		t.Fatal(err)
	}
	p.s.Work()
	st := p.until("the refusal", func(st publish.PulseStatus) bool { return st.State == publish.PulseError && st.LastError != "" })
	if st.Pending != 1 || st.Dead != 0 {
		t.Fatalf("without a stream: %+v", st)
	}

	// A subject outside evt. is one Pulse never takes.
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `DELETE FROM event_outbox`); err != nil {
		t.Fatal(err)
	}
	p.admin.Put(http.StatusOK, "/api/v1/settings/pulse", map[string]any{"enabled": true, "url": p.link.url(), "prefix": "other"}, nil)
	p.event("carol")
	p.until("the event to be given up", func(st publish.PulseStatus) bool { return st.Dead == 1 && st.Pending == 0 })
}

// Stopping while an event is on its way finishes and records it.
func TestPulseStopWhileSending(t *testing.T) {
	p := newPulseTest(t)
	p.put(true, p.creds())
	stop := p.s.StartJobs(context.Background())
	p.state(publish.PulseConnected)
	release := p.link.hold()
	defer release()
	p.event("bob")
	select {
	case <-p.sent: // Pulse has it, the answer is not there yet
	case <-time.After(20 * time.Second):
		t.Fatal("not sent")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stopped without the answer")
	case <-time.After(300 * time.Millisecond):
	}
	release()
	<-stopped
	if st := p.status(); st.Pending != 0 || st.Published != 1 {
		t.Fatalf("after the stop: %+v", st)
	}
	p.s.Work()
	p.quiet()
}

func TestPulseStopWhileUnreachable(t *testing.T) {
	for name, cut := range map[string]func(*pulseTest){
		"lost":      func(p *pulseTest) { p.link.down() },
		"no answer": func(p *pulseTest) { p.link.hold(); p.event("bob") },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPulseTest(t)
			p.put(true, p.creds())
			stop := p.s.StartJobs(context.Background())
			p.state(publish.PulseConnected)
			cut(p)
			time.Sleep(500 * time.Millisecond)
			start := time.Now()
			stop()
			p.s.Pulse.Close()
			// The server's shutdown limit is 15 seconds.
			if took := time.Since(start); took > 14*time.Second {
				t.Errorf("stopping took %s", took)
			}
		})
	}
}
