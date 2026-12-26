// Package setup creates the first administrator from the browser: whoever
// can read the server's log gets a one-time token that opens the setup page.
package setup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/netip"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/ratelimit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Service guards the setup of a new installation.
type Service struct {
	users    *identity.Users
	throttle *ratelimit.Backoff
	clientIP func(context.Context) netip.Addr

	mu     sync.Mutex
	digest *[sha256.Size]byte // of the token; nil: there is none
}

// New returns the service. throttle limits guesses per network address, which
// clientIP finds.
func New(users *identity.Users, throttle *ratelimit.Backoff, clientIP func(context.Context) netip.Addr) *Service {
	return &Service{users: users, throttle: throttle, clientIP: clientIP}
}

// Required says whether no account exists yet.
func (s *Service) Required(ctx context.Context) (bool, error) {
	any, err := s.users.Any(ctx)
	return !any, err
}

// NewToken makes the token that Complete accepts, replacing an earlier one.
// Only its digest is kept, in memory: a restart needs a new one.
func (s *Service) NewToken() string {
	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.digest = &digest
	return token
}

// valid compares in constant time, so the answer's timing tells nothing.
func (s *Service) valid(token string) bool {
	given := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.digest != nil && subtle.ConstantTimeCompare(given[:], s.digest[:]) == 1
}

// Complete creates the first administrator for the holder of the token. The
// token works until an account exists: a mistyped password does not use it up.
func (s *Service) Complete(ctx context.Context, token string, in identity.UserInput) (identity.User, error) {
	required, err := s.Required(ctx)
	if err != nil {
		return identity.User{}, err
	}
	if !required {
		return identity.User{}, identity.ErrSetUp
	}
	ip := s.clientIP(ctx)
	if !ip.IsValid() {
		// One shared key would let any client lock out all the others.
		return identity.User{}, apperr.New(apperr.CodeUnavailable, "the client's address is not known")
	}
	at, err := s.throttle.Attempt(ctx, "setup:"+ratelimit.IPKey(ip.String()))
	if err != nil {
		return identity.User{}, err
	}
	if !at.Allowed {
		e := apperr.New(apperr.CodeRateLimited, "too many attempts; wait and try again")
		e.RetryAfter = max(at.RetryAfter, time.Second)
		return identity.User{}, e
	}
	if !s.valid(token) {
		if err := at.Fail(context.WithoutCancel(ctx)); err != nil {
			return identity.User{}, err
		}
		return identity.User{}, apperr.New(apperr.CodeForbidden, "that is not the setup token; it is in the server's log")
	}
	if err := at.Succeed(context.WithoutCancel(ctx)); err != nil {
		return identity.User{}, err
	}
	u, err := s.users.CreateFirst(store.System(ctx, "setup"), in)
	if err != nil {
		return u, err
	}
	s.mu.Lock()
	s.digest = nil
	s.mu.Unlock()
	return u, nil
}
