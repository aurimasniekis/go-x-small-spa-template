// Package setup creates the first administrator from the browser: whoever
// can read the server's log gets a one-time token that opens the setup page.
// The token and its throttle come from go-x auth/setup.
package setup

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/aurimasniekis/go-x/apperr"
	authsetup "github.com/aurimasniekis/go-x/auth/setup"
	"github.com/aurimasniekis/go-x/ratelimit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Service guards the setup of a new installation.
type Service struct {
	setup    *authsetup.Setup[*request]
	clientIP func(context.Context) netip.Addr
}

// request carries one call of Complete to CreateFirst, which hands the created
// user back: the module returns only an error. A request is never shared, so
// parallel calls do not see each other's user.
type request struct {
	in   identity.UserInput
	user identity.User
}

// users adapts the identity store to the module's Users interface.
type users struct{ directory *identity.Users }

func (u users) HasUsers(ctx context.Context) (bool, error) {
	return u.directory.Any(ctx)
}

// CreateFirst creates the administrator as the server's own setup. It wraps
// the module's ErrDone when an account exists, which decides between parallel
// requests.
func (u users) CreateFirst(ctx context.Context, r *request) error {
	user, err := u.directory.CreateFirst(store.System(ctx, "setup"), r.in)
	if err != nil {
		if errors.Is(err, identity.ErrSetUp) {
			return fmt.Errorf("%w: %w", authsetup.ErrDone, err)
		}
		return err
	}
	r.user = user
	return nil
}

// New returns the service. throttle limits guesses per network address, which
// clientIP finds.
func New(directory *identity.Users, throttle *ratelimit.Backoff, clientIP func(context.Context) netip.Addr) (*Service, error) {
	s, err := authsetup.New[*request](users{directory: directory}, throttle)
	if err != nil {
		return nil, err
	}
	return &Service{setup: s, clientIP: clientIP}, nil
}

// Required says whether no account exists yet.
func (s *Service) Required(ctx context.Context) (bool, error) {
	return s.setup.Required(ctx)
}

// NewToken makes the token that Complete accepts, replacing an earlier one.
// Only its digest is kept, in memory: a restart needs a new one. It returns
// identity.ErrSetUp when an account exists, which is not a failure at start,
// and another error when the store or the random source fails.
func (s *Service) NewToken() (string, error) {
	token, err := s.setup.NewToken(context.Background())
	if errors.Is(err, authsetup.ErrDone) {
		return "", identity.ErrSetUp
	}
	return token, err
}

// Complete creates the first administrator for the holder of the token. The
// token works until an account exists: a mistyped password does not use it up.
// A client whose address is unknown is refused: the throttle would share one
// limit among all of them, and one of them could lock out the rest.
func (s *Service) Complete(ctx context.Context, token string, in identity.UserInput) (identity.User, error) {
	required, err := s.setup.Required(ctx)
	if err != nil {
		return identity.User{}, err
	}
	if !required {
		return identity.User{}, identity.ErrSetUp
	}
	ip := s.clientIP(ctx)
	if !ip.IsValid() {
		return identity.User{}, apperr.New(apperr.CodeUnavailable, "the client's address is not known")
	}
	r := &request{in: in}
	err = s.setup.Complete(ctx, ratelimit.IPKey(ip.String()), token, r)
	switch {
	case errors.Is(err, authsetup.ErrDone):
		return identity.User{}, identity.ErrSetUp
	case errors.Is(err, authsetup.ErrToken):
		// The words of the server before the module: the token is in the log.
		return identity.User{}, apperr.New(apperr.CodeForbidden, "that is not the setup token; it is in the server's log")
	case err != nil:
		return identity.User{}, err
	}
	return r.user, nil
}
