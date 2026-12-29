package app_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// creds makes a .creds file like Pulse issues, signed by account.
func creds(t *testing.T, account nkeys.KeyPair, client string) string {
	t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := kp.PublicKey()
	uc := jwt.NewUserClaims(pub)
	uc.Name = client
	uc.Tags.Add("pulse-client:" + client)
	token, err := uc.Encode(account)
	if err != nil {
		t.Fatal(err)
	}
	seed, _ := kp.Seed()
	out, err := jwt.FormatUserConfig(token, seed)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestSettings(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	const path = "/api/v1/settings/general"
	etag := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	good := map[string]any{"instance_name": "Home", "timezone": "Europe/Vilnius"}
	admin.Want(http.StatusPreconditionRequired, "PUT", path, good, nil)
	var p problem
	admin.Want(http.StatusUnprocessableEntity, "PUT", path, map[string]any{"instance_name": " ", "timezone": "Mars/Base"}, &p, http.Header{"If-Match": {etag}})
	if len(p.Errors) != 2 || p.Errors[0].Field != "instance_name" || p.Errors[1].Field != "timezone" {
		t.Errorf("field errors: %+v", p)
	}
	admin.Want(http.StatusOK, "PUT", path, good, nil, http.Header{"If-Match": {etag}})
	admin.Want(http.StatusPreconditionFailed, "PUT", path, good, nil, http.Header{"If-Match": {etag}})
	var f struct{ Name, Timezone string }
	admin.Want(http.StatusOK, "GET", "/api/v1/features", nil, &f)
	if f.Name != "Home" || f.Timezone != "Europe/Vilnius" {
		t.Errorf("features after the change: %+v", f)
	}
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=settings.update", nil, &log)
	if len(log.Items) != 1 || log.Items[0].Target.ID != "general" {
		t.Errorf("audit: %+v", log.Items)
	}
}

// A secret is kept, replaced and removed on purpose only, and never returned.
func TestSettingsSecrets(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	const path = "/api/v1/settings/pulse"
	account, _ := nkeys.CreateAccount()
	first, second := creds(t, account, "first"), creds(t, account, "second")
	base := func(more map[string]any) map[string]any {
		m := map[string]any{"enabled": false, "url": "nats://127.0.0.1:1", "prefix": "evt.test"}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	stored := func() string {
		t.Helper()
		v, err := settings.Pulse.Secret(t.Context(), s.Store, "credentials")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	admin.Put(http.StatusUnprocessableEntity, path, base(map[string]any{"credentials": "nonsense"}), nil)
	admin.Put(http.StatusOK, path, base(map[string]any{"credentials": first}), nil)
	if stored() != first {
		t.Fatal("the secret was not stored")
	}
	for name, body := range map[string]map[string]any{"left out": base(nil), "empty": base(map[string]any{"credentials": ""})} {
		var got map[string]any
		admin.Put(http.StatusOK, path, body, &got)
		if stored() != first || got["has_credentials"] != true {
			t.Fatalf("%s: the secret is gone, or not reported: %v", name, got)
		}
	}
	admin.Put(http.StatusOK, path, base(map[string]any{"credentials": second}), nil)
	if stored() != second {
		t.Fatal("the secret was not replaced")
	}
	admin.Put(http.StatusUnprocessableEntity, path, base(map[string]any{"credentials": first, "clear_credentials": true}), nil)

	for _, p := range []string{path, "/api/v1/audit-events?limit=200", "/api/v1/pulse/status"} {
		res := admin.Do(t.Context(), "GET", p, nil, nil)
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if strings.Contains(string(b), "BEGIN") || strings.Contains(string(b), second[60:100]) {
			t.Errorf("%s returns the secret: %s", p, b)
		}
	}
	var plain int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM settings_secrets WHERE instr(sealed, 'NKEY')`).Scan(&plain); err != nil || plain != 0 {
		t.Errorf("the secret is stored in the clear (%v)", err)
	}
	var got map[string]any
	admin.Put(http.StatusOK, path, base(map[string]any{"clear_credentials": true}), &got)
	if stored() != "" || got["has_credentials"] != false {
		t.Errorf("the secret was not removed: %v", got)
	}

	admin.Put(http.StatusOK, path, base(map[string]any{"credentials": first}), nil)
	if err := settings.Pulse.Reset(store.System(t.Context(), "test"), s.Store); err != nil || stored() != "" {
		t.Errorf("reset kept the secret (%v)", err)
	}
}
