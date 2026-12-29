package app_test

import (
	"context"
	"maps"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

func noBootstrap(c *config.Config) { c.Bootstrap.Password = gxconfig.Secret{} }

func setupBody(token, username string) map[string]string {
	return map[string]string{"token": token, "username": username, "display_name": "First", "password": apptest.AdminPassword}
}

func required(s *apptest.Server) bool {
	var out struct {
		Required bool `json:"required"`
	}
	s.Anonymous().Want(http.StatusOK, "GET", "/api/v1/setup", nil, &out)
	return out.Required
}

func TestSetupWithLoggedToken(t *testing.T) {
	t.Parallel()
	s, _ := apptest.Serve(t, noBootstrap)
	if !required(s) {
		t.Fatal("a server without users does not ask for setup")
	}
	var m []string
	apptest.Eventually(t, "logging the token", func() bool {
		m = regexp.MustCompile(`"setup_token":"([^"]+)"`).FindStringSubmatch(s.Logs())
		return m != nil
	})
	c := s.Anonymous()
	var wrong problem
	c.Want(http.StatusForbidden, "POST", "/api/v1/setup", setupBody("wrong", "root"), &wrong)
	if !strings.Contains(wrong.Detail, "it is in the server's log") {
		t.Errorf("a wrong token: %q", wrong.Detail)
	}
	// A mistake in the form does not use the token up.
	weak := setupBody(m[1], "root")
	weak["password"] = "x"
	var p problem
	c.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/setup", weak, &p)
	if len(p.Errors) == 0 || p.Errors[0].Field != "password" {
		t.Errorf("a weak password: %+v", p)
	}
	c.Want(http.StatusCreated, "POST", "/api/v1/setup", setupBody(m[1], "root"), nil)
	if required(s) {
		t.Error("setup is still open")
	}
	c.Want(http.StatusNotFound, "POST", "/api/v1/setup", setupBody(m[1], "second"), nil)
	root := s.SignIn("root", apptest.AdminPassword)
	root.Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
	// The first account is made by the setup, the server's own work.
	var events list[auditEvent]
	root.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=user.create", nil, &events)
	if len(events.Items) != 1 || events.Items[0].Actor.Name != "setup" {
		t.Errorf("the audit entry of the first account: %+v", events.Items)
	}
}

// The throttle counts a wrong token under the client's address, once, with the
// module's prefix. One address has one limit, and no other check shares it.
func TestSetupWrongTokenIsCountedPerAddress(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	if _, err := s.Setup.NewToken(); err != nil {
		t.Fatal(err)
	}
	s.Anonymous().Want(http.StatusForbidden, "POST", "/api/v1/setup", setupBody("wrong", "root"), nil)
	rows, err := s.Store.Read().QueryContext(t.Context(), `SELECT key, failures FROM auth_login_throttle`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]int{}
	for rows.Next() {
		var key string
		var failures int
		if err := rows.Scan(&key, &failures); err != nil {
			t.Fatal(err)
		}
		got[key] = failures
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"setup:127.0.0.1": 1}; !maps.Equal(got, want) {
		t.Errorf("throttle rows %v, want %v", got, want)
	}
}

func TestSetupTokenRace(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	token, err := s.Setup.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	codes := make(chan int, 12)
	for i := range cap(codes) {
		wg.Go(func() {
			res := s.Anonymous().Do(t.Context(), "POST", "/api/v1/setup", setupBody(token, "admin"+string(rune('a'+i))), nil)
			_ = res.Body.Close()
			codes <- res.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	count := map[int]int{}
	for c := range codes {
		count[c]++
	}
	// A loser sees the token used up (403) or the account made (404), never a
	// conflict. Its wrong token counts against the address, so later losers may
	// be throttled (429) instead; that too means no second account.
	for c := range count {
		if c != http.StatusCreated && c != http.StatusForbidden && c != http.StatusNotFound && c != http.StatusTooManyRequests {
			t.Errorf("a loser got %d, want 403, 404 or 429; answers %v", c, count)
		}
	}
	var n int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 || count[http.StatusCreated] != 1 {
		t.Errorf("%d users, answers %v", n, count)
	}
}

func TestSetupGuessesAreThrottled(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	token, err := s.Setup.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	c := s.Anonymous()
	var limited http.Header
	for range 30 {
		res := c.Do(t.Context(), "POST", "/api/v1/setup", setupBody("guess", "root"), nil)
		_ = res.Body.Close()
		if res.StatusCode == http.StatusTooManyRequests {
			limited = res.Header
			break
		}
	}
	if limited == nil || limited.Get("Retry-After") == "" {
		t.Fatalf("30 guesses were not throttled: %v", limited)
	}
	if n, err := strconv.Atoi(limited.Get("Retry-After")); err != nil || n < 1 {
		t.Errorf("Retry-After = %q, want whole seconds of at least 1", limited.Get("Retry-After"))
	}
	// Not even the right token gets through now.
	c.Want(http.StatusTooManyRequests, "POST", "/api/v1/setup", setupBody(token, "root"), nil)
	if !required(s) {
		t.Error("a throttled request created the administrator")
	}
}

func TestNoSetupWithoutToken(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap) // no token was made
	s.Anonymous().Want(http.StatusForbidden, "POST", "/api/v1/setup", setupBody("", "root"), nil)
}

// A request whose address is unknown is refused before the throttle: all such
// clients would share one limit. Once an account exists, the answer is 404 even
// without an address.
func TestSetupNeedsClientAddress(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	token, err := s.Setup.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	admin := identity.UserInput{Username: "root", DisplayName: "First", Password: apptest.AdminPassword}
	if _, err := s.Setup.Complete(context.Background(), token, admin); apperr.CodeOf(err) != apperr.CodeUnavailable {
		t.Fatalf("no client address: %v", err)
	}
	if !required(s) {
		t.Fatal("a request without an address created the administrator")
	}
	s.Anonymous().Want(http.StatusCreated, "POST", "/api/v1/setup", setupBody(token, "root"), nil)
	if _, err := s.Setup.Complete(context.Background(), token, admin); apperr.CodeOf(err) != apperr.CodeNotFound {
		t.Fatalf("after setup, without an address: %v", err)
	}
}

// The start offers the token only while no account exists. An account made
// first, as create-admin makes one, is not an error: the start goes on.
func TestStartDoesNotOfferSetupAfterAccount(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	admin := identity.UserInput{Username: "root", DisplayName: "First", Password: apptest.AdminPassword}
	if _, err := s.Users.CreateFirst(store.System(t.Context(), "test"), admin); err != nil {
		t.Fatal(err)
	}
	if err := app.OfferSetup(s.App); err != nil {
		t.Fatalf("the start stopped: %v", err)
	}
	if strings.Contains(s.Logs(), "setup_token") {
		t.Error("a token was offered after an account exists")
	}
}

// Any other error stops the start: here the store cannot answer.
func TestStartStopsOnSetupStoreError(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, noBootstrap)
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := app.OfferSetup(s.App); err == nil {
		t.Error("the start went on without a token")
	}
}

func TestBootstrapLeavesSetupClosed(t *testing.T) {
	t.Parallel()
	s, _ := apptest.Serve(t)
	if required(s) || strings.Contains(s.Logs(), "setup_token") {
		t.Error("setup is open although bootstrap made an administrator")
	}
}
