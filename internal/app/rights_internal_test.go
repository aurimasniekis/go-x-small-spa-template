package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/changefeed"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

type grants []rbac.Grant

func (g grants) LoadGrants(context.Context) ([]rbac.Grant, error) { return g, nil }

func testRights(t *testing.T, perm rbac.Permission) *rights {
	t.Helper()
	engine, err := rbac.New(t.Context(), rbac.Policy{Roles: map[rbac.Role][]rbac.Permission{"r": {perm}}},
		grants{{Subject: "u", Role: "r", Domain: identity.Domain}})
	if err != nil {
		t.Fatal(err)
	}
	r := newRights(t.Context(), engine, slog.New(slog.DiscardHandler))
	t.Cleanup(r.close)
	return r
}

// Whatever is missing about a stream's caller, it hears nothing.
func TestMayHear(t *testing.T) {
	perm := rbac.Permission{Object: "users", Action: "manage"}
	a := &App{rights: testRights(t, perm)}
	hear := a.mayHear(map[string]rbac.Permission{"user": perm})
	for name, c := range map[string]struct {
		listener *listener
		kind     string
		want     bool
	}{
		"session":             {&listener{userID: "u"}, "user", true},
		"token":               {&listener{userID: "u", fromToken: true, scope: []rbac.Permission{perm}}, "user", true},
		"nobody":              {nil, "user", false},
		"another user":        {&listener{userID: "v"}, "user", false},
		"token without scope": {&listener{userID: "u", fromToken: true}, "user", false},
		"unknown kind":        {&listener{userID: "u"}, "secret", false},
	} {
		ctx := t.Context()
		if c.listener != nil {
			c.listener.may = map[rbac.Permission]bool{}
			ctx = context.WithValue(ctx, listenerKey{}, c.listener)
		}
		if got := hear(ctx, changefeed.Change{Type: c.kind}); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// There are answers again only when every change that began is loaded.
func TestRightsWaitForEveryChange(t *testing.T) {
	r := testRights(t, rbac.Permission{Object: "users", Action: "manage"})
	answers := func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		_, _, ok := r.current(ctx)
		return ok
	}
	first, second := r.Changing(), r.Changing()
	for _, load := range []func(context.Context) error{first, second} {
		if answers() {
			t.Fatal("answers while a change is not loaded")
		}
		if err := load(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if !answers() {
		t.Fatal("no answers after the last load")
	}
}
