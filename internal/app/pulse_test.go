package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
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
	watch   *nats.Subscription // fills sent
	log     *logBuffer
}

// logBuffer collects the server's log.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Each test has a server and a NATS of its own and mostly waits for them, so
// they run side by side.
func newPulseTest(t *testing.T) *pulseTest {
	t.Helper()
	t.Parallel()
	p := &pulseTest{t: t, sent: make(chan *nats.Msg, 64), log: &logBuffer{}}
	p.s = apptest.NewWith(t, func(o *app.Options) {
		o.Log = slog.New(slog.NewJSONHandler(p.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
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
	if p.watch, err = nc.ChanSubscribe("evt.>", p.sent); err != nil {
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

func (p *pulseTest) wantDisconnected() {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(p.connections()) != 0 {
		if time.Now().After(deadline) {
			p.t.Fatal("still connected")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// jetStream is a client that may change the streams.
func (p *pulseTest) jetStream() jetstream.JetStream {
	p.t.Helper()
	admin := []byte(creds(p.t, p.account, "admin"))
	token, _ := jwt.ParseDecoratedJWT(admin)
	kp, _ := jwt.ParseDecoratedNKey(admin)
	seed, _ := kp.Seed()
	nc, err := nats.Connect(p.ns.ClientURL(), nats.UserJWTAndSeed(token, string(seed)))
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		p.t.Fatal(err)
	}
	return js
}

// queue puts an event of a user into the outbox, as made at the time given.
func (p *pulseTest) queue(name string, made time.Time) {
	p.t.Helper()
	if err := p.s.Store.DB.Tx(p.t.Context(), "test.queue", func(tx *sqlitedb.Tx) error {
		_, err := outbox.Enqueue(p.t.Context(), tx, outbox.Message{ID: "evt_" + name, Subject: "evt." + config.Name + ".user.created",
			Type: publish.TypeOf("user.created"), Payload: []byte(`{"username":"` + name + `"}`),
			Headers: map[string]string{"ce-time": made.UTC().Format(time.RFC3339Nano)}})
		return err
	}); err != nil {
		p.t.Fatal(err)
	}
}

// Events that waited longer than the refusal limit are not given up at the
// first refusals.
func TestPulseOldEventsRefused(t *testing.T) {
	t.Parallel()
	missing := func(p *pulseTest, js jetstream.JetStream) (mend func() error) {
		if err := js.DeleteStream(p.t.Context(), pulse.DefaultStream); err != nil {
			p.t.Fatal(err)
		}
		return func() error {
			_, err := js.CreateStream(p.t.Context(), jetstream.StreamConfig{Name: pulse.DefaultStream, Subjects: []string{"evt.>"}})
			return err
		}
	}
	full := func(p *pulseTest, js jetstream.JetStream) (mend func() error) {
		cfg := jetstream.StreamConfig{Name: pulse.DefaultStream, Subjects: []string{"evt.>"}, MaxMsgs: 1, Discard: jetstream.DiscardNew}
		if _, err := js.UpdateStream(p.t.Context(), cfg); err != nil {
			p.t.Fatal(err)
		}
		if _, err := js.Publish(p.t.Context(), "evt.test.filler.made", nil); err != nil {
			p.t.Fatal(err)
		}
		return func() error {
			cfg.MaxMsgs = -1
			_, err := js.UpdateStream(p.t.Context(), cfg)
			return err
		}
	}
	for name, breaks := range map[string]func(*pulseTest, jetstream.JetStream) func() error{"missing stream": missing, "full stream": full} {
		t.Run(name, func(t *testing.T) {
			p := newPulseTest(t)
			mend := breaks(p, p.jetStream())
			old := time.Now().Add(-8 * 24 * time.Hour)
			for _, n := range []string{"one", "two", "three"} {
				p.queue(n, old)
			}
			// The outbox counts an event's age from its row.
			if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE event_outbox SET created_at = ?`, old.UnixMilli()); err != nil {
				t.Fatal(err)
			}
			p.put(true, p.creds())
			p.s.Work()
			st := p.until("the refusal", func(st publish.PulseStatus) bool { return st.LastError != "" })
			if st.Pending != 3 || st.Dead != 0 {
				t.Fatalf("after a refusal: %+v", st)
			}
			// A second attempt.
			time.Sleep(2 * time.Second)
			if st := p.status(); st.Pending != 3 || st.Dead != 0 {
				t.Fatalf("after more refusals: %+v", st)
			}
			if err := mend(); err != nil {
				t.Fatal(err)
			}
			p.until("all to be sent", func(st publish.PulseStatus) bool { return st.Published == 3 && st.Pending == 0 && st.Dead == 0 })
		})
	}
}

func TestPulseSubjectPrefix(t *testing.T) {
	p := newPulseTest(t)
	body := func(prefix string) map[string]any {
		return map[string]any{"enabled": true, "url": p.link.url(), "prefix": prefix, "credentials": p.creds()}
	}
	const path = "/api/v1/settings/pulse"
	for _, prefix := range []string{"", "starter", "other.x", "evt", "evt.", "evt..x", "evt.MyApp", "evt.a$b", "evt.a/b", "evt.a\nb", "evt.a b", "evt.*"} {
		p.admin.Put(http.StatusUnprocessableEntity, path, body(prefix), nil)
	}
	for _, prefix := range []string{"evt.test", "evt.my-app.a_1", "evt." + config.Name} {
		p.admin.Put(http.StatusOK, path, body(prefix), nil)
	}
	// One stored by an earlier version is named in the status.
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE settings SET value = json_set(value, '$.prefix', 'other') WHERE section = 'pulse'`); err != nil {
		t.Fatal(err)
	}
	if st := p.status(); st.State != publish.PulseError || !strings.Contains(st.Error, `subject prefix "other"`) {
		t.Errorf("status: %+v", st)
	}

	// Events made with it that are given up after the correction leave no error.
	p.s.Work()
	p.link.down()
	p.event("carol")
	p.event("dave")
	// Only the prefix: new credentials would connect anew.
	save := func(prefix string) {
		b := body(prefix)
		delete(b, "credentials")
		p.admin.Put(http.StatusOK, path, b, nil)
	}
	save("evt." + config.Name)
	p.link.up()
	p.admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, nil)
	st := p.until("both to be given up", func(st publish.PulseStatus) bool { return st.Dead == 2 })
	if st.State != publish.PulseConnected || st.Error != "" || st.LastError != "" {
		t.Errorf("status: %+v", st)
	}

	// The error of an event given up for another reason stays when the prefix
	// changes.
	if err := p.s.Store.DB.Tx(t.Context(), "test.queue", func(tx *sqlitedb.Tx) error {
		_, err := outbox.Enqueue(t.Context(), tx, outbox.Message{ID: "evt_large", Subject: "evt." + config.Name + ".user.created",
			Type: publish.TypeOf("user.created"), Payload: make([]byte, 2<<20)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p.event("erin") // wakes the relay
	p.until("the large one to be given up", func(st publish.PulseStatus) bool { return st.Dead == 3 && st.Published == 1 })
	before := p.status().LastError
	save("evt.renamed")
	if st := p.status(); before == "" || st.LastError != before {
		t.Errorf("last error %q, before the change %q", st.LastError, before)
	}
}

func TestPulseAddresses(t *testing.T) {
	p := newPulseTest(t)
	p.s.Work()
	const path = "/api/v1/settings/pulse"
	body := func(url string) map[string]any {
		return map[string]any{"enabled": false, "url": url, "prefix": "evt." + config.Name}
	}
	for _, url := range []string{
		"nats://user:secret@a:4222", "nats://a:4222,nats://user:secret@b:4222", "nats://a:4222,nats://secret@b:4222",
		"nats://a:4222,user:secret@b:4222", "nats://a:4222/user:secret@b", "nats://a:4222?x=secret", "nats://a:4222#secret",
		"nats://a:4222,nats://b:4222/path", "wss://a/user:secret@b", "wss://a/user:secret%40b", "nats://a:4222,b:4222", "nats://a:4222,http://b", ",",
	} {
		p.admin.Put(http.StatusUnprocessableEntity, path, body(url), nil)
	}
	var problem map[string]any
	p.admin.Put(http.StatusUnprocessableEntity, path, body("nats://a:4222,b:4222"), &problem)
	if s := fmt.Sprint(problem); !strings.Contains(s, "each with its scheme") {
		t.Errorf("problem: %s", s)
	}
	for _, url := range []string{"tls://a:4222", "nats://a:4222/", "nats://a:4222, tls://b:4222,", "wss://a/nats"} {
		p.admin.Put(http.StatusOK, path, body(url), nil)
	}

	// What is shown and logged of an address has no user information.
	p.put(true, p.creds())
	p.state(publish.PulseConnected)
	stored := strings.Replace(p.link.url(), "nats://", "nats://user:hidden-word@", 1)
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE settings SET value = json_set(value, '$.url', ?) WHERE section = 'pulse'`, stored); err != nil {
		t.Fatal(err)
	}
	var st publish.PulseStatus
	p.admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, &st)
	if st.State != publish.PulseConnected || st.URL != p.link.url() {
		t.Errorf("status: %+v", st)
	}
	var got settings.PulseValues
	p.admin.Want(http.StatusOK, "GET", path, nil, &got)
	if got.URL != p.link.url() {
		t.Errorf("settings show %q", got.URL)
	}
	if log := p.log.String(); strings.Contains(log, "hidden-word") {
		t.Errorf("logged: %s", log)
	}

	// Saving a list as it is shown keeps every address, and the audit log says
	// that it changed.
	list := stored + "," + stored
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE settings SET value = json_set(value, '$.url', ?) WHERE section = 'pulse'`, list); err != nil {
		t.Fatal(err)
	}
	p.admin.Want(http.StatusOK, "GET", path, nil, &got)
	if want := p.link.url() + "," + p.link.url(); got.URL != want {
		t.Fatalf("settings show %q, want %q", got.URL, want)
	}
	p.admin.Put(http.StatusOK, path, map[string]any{"enabled": true, "url": got.URL, "prefix": got.Prefix}, nil)
	saved, err := settings.Pulse.AsStored(t.Context(), p.s.Store.Read())
	if err != nil {
		t.Fatal(err)
	}
	if saved.URL != got.URL {
		t.Errorf("stored %q, want %q", saved.URL, got.URL)
	}
	var events json.RawMessage
	p.admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=settings.update&limit=1", nil, &events)
	if s := string(events); !strings.Contains(s, `"changed":["url"]`) || strings.Contains(s, "hidden-word") {
		t.Errorf("audit events: %s", s)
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

	// Removing the credentials disconnects, and events wait.
	p.admin.Put(http.StatusOK, "/api/v1/settings/pulse", map[string]any{
		"enabled": true, "url": p.link.url(), "prefix": "evt." + config.Name, "clear_credentials": true,
	}, nil)
	p.until("no credentials", func(st publish.PulseStatus) bool {
		return st.State == publish.PulseError && strings.HasPrefix(st.Error, "no credentials are stored")
	})
	p.wantDisconnected()
	p.event("dave")
	p.quiet()
	var bare publish.PulseStatus
	p.admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, &bare)
	if bare.State != publish.PulseError || !strings.HasPrefix(bare.Error, "no credentials are stored") || bare.Pending != 1 || bare.LastError != "" || bare.ClientID != "" {
		t.Fatalf("without credentials: %+v", bare)
	}
	p.put(true, second)
	p.wantSent("dave")
	p.put(true, wrong)
	p.until("the refusal", func(st publish.PulseStatus) bool { return st.State == publish.PulseError })

	// Turning Pulse off disconnects, also then.
	p.put(false, "")
	p.state(publish.PulseDisabled)
	p.wantDisconnected()

	// No credential shows up anywhere.
	shown := p.log.String()
	if !strings.Contains(shown, "connected to Pulse") {
		t.Fatalf("the log is not read: %q", shown)
	}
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
	js := p.jetStream()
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
	// Saving refuses it, so it is stored as an earlier version did.
	if _, err := p.s.Store.Write().ExecContext(t.Context(), `UPDATE settings SET value = json_set(value, '$.prefix', 'other') WHERE section = 'pulse'`); err != nil {
		t.Fatal(err)
	}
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
	t.Parallel()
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
