package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

type received struct {
	header http.Header
	body   []byte
}

func TestWebhooks(t *testing.T) {
	t.Parallel()
	var fail atomic.Bool
	got := make(chan received, 20)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- received{r.Header, b}
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer target.Close()
	s := apptest.New(t)
	admin := s.Admin()
	hook := map[string]any{"name": "Automation", "url": target.URL + "/hook?key=hidden", "enabled": true, "event_types": []string{"user.*"}}

	// Private networks and plain HTTP are refused until the settings allow them.
	var p problem
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/webhooks", hook, &p)
	if len(p.Errors) != 1 || p.Errors[0].Field != "url" {
		t.Fatalf("a loopback webhook: %+v", p)
	}
	admin.Put(http.StatusOK, "/api/v1/settings/webhooks", map[string]any{"allow_http": true, "allowed_networks": []string{"127.0.0.0/8"}}, nil)
	var w struct {
		publish.Webhook
		Secret string `json:"secret"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/webhooks", hook, &w)
	if w.Secret == "" || !strings.HasSuffix(w.Secret, w.SecretHint) {
		t.Fatalf("created %+v", w)
	}
	s.Work()

	// The API never shows the secret again.
	res := admin.Do(t.Context(), "GET", "/api/v1/webhooks/"+w.ID, nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if strings.Contains(string(b), w.Secret) {
		t.Error("the secret is returned")
	}

	next := func() received {
		t.Helper()
		select {
		case r := <-got:
			return r
		case <-time.After(10 * time.Second):
			t.Fatal("no delivery")
			return received{}
		}
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	r := next()
	var e publish.Envelope
	if err := json.Unmarshal(r.body, &e); err != nil || e.Type != publish.TypeOf("user.created") || e.SpecVersion != "1.0" {
		t.Fatalf("delivered %s (%v)", r.body, err)
	}
	sig := r.header.Get(publish.HeaderSignature)
	if !verifies(w.Secret, sig, r.body, time.Now(), time.Minute) || !verifies(w.Secret, sig, r.body, time.Now(), 10*time.Second) {
		t.Error("the signature does not verify, or is not of now")
	}
	if verifies(w.Secret, sig, append(r.body, ' '), time.Now(), time.Minute) || verifies(w.Secret, sig, r.body, time.Now().Add(time.Hour), time.Minute) {
		t.Error("a changed body or an old signature verifies")
	}

	// A failed delivery is kept, and sent again on request.
	fail.Store(true)
	var d publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d)
	next()
	if d.Status != "failed" || d.ResponseStatus != http.StatusInternalServerError || d.Attempts != 1 || d.NextAttemptAt.Before(time.Now()) {
		t.Fatalf("failed delivery: %+v", d)
	}
	fail.Store(false)
	var again publish.Delivery
	admin.Want(http.StatusOK, "POST", "/api/v1/webhook-deliveries/"+d.ID+"/retry", nil, &again)
	next()
	if again.ID != d.ID || again.Status != "succeeded" || again.Attempts != 1 || !again.NextAttemptAt.IsZero() { // attempts start over
		t.Errorf("after the retry: %+v", again)
	}
	admin.Want(http.StatusConflict, "POST", "/api/v1/webhook-deliveries/"+d.ID+"/retry", nil, nil)

	// A new secret signs from then on.
	old := w.Secret
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/rotate-secret", nil, &w)
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, nil)
	r = next()
	sig = r.header.Get(publish.HeaderSignature)
	if w.Secret == old || !verifies(w.Secret, sig, r.body, time.Now(), time.Minute) || verifies(old, sig, r.body, time.Now(), time.Minute) {
		t.Error("the rotated secret is not the one that signs")
	}

	var first, second list[publish.Delivery]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhook-deliveries?limit=2&webhook_id="+w.ID, nil, &first)
	admin.Want(http.StatusOK, "GET", "/api/v1/webhook-deliveries?limit=2&cursor="+first.Next, nil, &second)
	if len(first.Items) != 2 || len(second.Items) != 1 || second.Next != "" || second.Items[0].EventType != "user.created" {
		t.Errorf("deliveries: %+v then %+v", first, second)
	}

	// Tightening the policy stops deliveries to a webhook that exists.
	admin.Put(http.StatusOK, "/api/v1/settings/webhooks", map[string]any{"allow_http": true, "allowed_networks": []string{}}, nil)
	admin.Want(http.StatusOK, "POST", "/api/v1/webhooks/"+w.ID+"/test", nil, &d)
	if d.Status != "failed" || d.ResponseStatus != 0 || len(got) != 0 {
		t.Errorf("delivery against the policy: %+v", d)
	}
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=webhook.create", nil, &log)
	if raw, _ := json.Marshal(log); strings.Contains(string(raw), "hidden") || len(log.Items) != 1 {
		t.Errorf("audit: %s", raw)
	}
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/webhooks/"+w.ID, nil, nil)
	admin.Want(http.StatusNotFound, "GET", "/api/v1/webhooks/"+w.ID, nil, nil)
}

// natsServer starts NATS with JetStream as Pulse runs it: operator mode, users
// signed by an account and tagged with their Pulse client ID.
func natsServer(t *testing.T) (ns *server.Server, account nkeys.KeyPair) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	op, err := nkeys.CreateOperator()
	must(err)
	opPub, _ := op.PublicKey()
	oc := jwt.NewOperatorClaims(opPub)
	resolver := &server.MemAccResolver{}
	newAccount := func(js bool) (nkeys.KeyPair, string) {
		kp, err := nkeys.CreateAccount()
		must(err)
		pub, _ := kp.PublicKey()
		ac := jwt.NewAccountClaims(pub)
		if js {
			ac.Limits.JetStreamLimits = jwt.JetStreamLimits{MemoryStorage: -1, DiskStorage: -1, Streams: -1, Consumer: -1}
		}
		token, err := ac.Encode(op)
		must(err)
		must(resolver.Store(pub, token))
		return kp, pub
	}
	_, system := newAccount(false)
	oc.SystemAccount = system
	account, _ = newAccount(true)
	ns, err = server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true,
		TrustedOperators: []*jwt.OperatorClaims{oc}, AccountResolver: resolver, SystemAccount: system})
	must(err)
	go ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("NATS did not start")
	}
	t.Cleanup(ns.Shutdown)
	admin := creds(t, account, "admin")
	token, _ := jwt.ParseDecoratedJWT([]byte(admin))
	kp, _ := jwt.ParseDecoratedNKey([]byte(admin))
	seed, _ := kp.Seed()
	nc, err := nats.Connect(ns.ClientURL(), nats.UserJWTAndSeed(token, string(seed)))
	must(err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	must(err)
	_, err = js.CreateStream(t.Context(), jetstream.StreamConfig{Name: pulse.DefaultStream, Subjects: []string{"evt.>"}})
	must(err)
	return ns, account
}

func TestPulse(t *testing.T) {
	t.Parallel()
	ns, account := natsServer(t)
	url := ns.ClientURL()
	s := apptest.New(t)
	s.Work()
	admin := s.Admin()
	var st publish.PulseStatus
	if admin.Want(http.StatusOK, "GET", "/api/v1/pulse/status", nil, &st); st.State != publish.PulseDisabled {
		t.Fatalf("before the settings: %+v", st)
	}
	prefix := "evt." + config.Name
	put := func(url string) {
		admin.Put(http.StatusOK, "/api/v1/settings/pulse", map[string]any{"enabled": true, "url": url, "prefix": prefix, "credentials": creds(t, account, "app")}, nil)
	}
	// Events wait while Pulse is away.
	put("nats://127.0.0.1:1")
	if admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, &st); st.State != publish.PulseError || st.Error == "" {
		t.Fatalf("an unreachable Pulse: %+v", st)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	if admin.Want(http.StatusOK, "GET", "/api/v1/pulse/status", nil, &st); st.Pending != 1 {
		t.Fatalf("the event does not wait: %+v", st)
	}

	watcher, err := pulse.Connect(url, pulse.WithCreds([]byte(creds(t, account, "watcher"))))
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	got := make(chan pulse.Event, 8)
	sub, err := watcher.Subscribe(t.Context(), prefix+".>", func(_ context.Context, e pulse.Event) error { got <- e; return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Stop()
	put(url)
	if admin.Want(http.StatusOK, "POST", "/api/v1/pulse/test", nil, &st); st.State != publish.PulseConnected || st.ClientID != "app" {
		t.Fatalf("connected: %+v", st)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("eve", "viewer"), nil)
	types := 0
	for deadline := time.After(20 * time.Second); types < 1; {
		select {
		case e := <-got:
			if e.Type != publish.TypeOf("user.created") {
				t.Errorf("published %+v", e)
			}
			types++
		case <-deadline:
			t.Fatal("nothing arrived at Pulse")
		}
	}
}
