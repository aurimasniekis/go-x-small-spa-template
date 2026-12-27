package app_test

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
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
	c.Want(http.StatusForbidden, "POST", "/api/v1/setup", setupBody("wrong", "root"), nil)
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
	s.SignIn("root", apptest.AdminPassword).Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
}

func TestSetupTokenRace(t *testing.T) {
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
	var n int
	if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 || count[http.StatusCreated] != 1 {
		t.Errorf("%d users, answers %v", n, count)
	}
}

func TestSetupGuessesAreThrottled(t *testing.T) {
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
	s := apptest.New(t, noBootstrap) // no token was made
	s.Anonymous().Want(http.StatusForbidden, "POST", "/api/v1/setup", setupBody("", "root"), nil)
}

// A request whose address is unknown is refused before the throttle: all such
// clients would share one limit. Once an account exists, the answer is 404 even
// without an address.
func TestSetupNeedsClientAddress(t *testing.T) {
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

func TestBootstrapLeavesSetupClosed(t *testing.T) {
	s, _ := apptest.Serve(t)
	if required(s) || strings.Contains(s.Logs(), "setup_token") {
		t.Error("setup is open although bootstrap made an administrator")
	}
}
