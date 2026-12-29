package identity

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/sqlusers"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/storetest"
)

func TestAccountLocks(t *testing.T) {
	var l accountLocks
	first, err := l.lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	other, err := l.lock(t.Context(), "b")
	if err != nil {
		t.Fatal(err)
	}
	other()

	// Waiting ends with the request.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.lock(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("waited for a held lock: %v", err)
	}

	// A panic releases it.
	first()
	func() {
		defer func() { _ = recover() }()
		unlock, err := l.lock(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		panic("in a change")
	}()
	again, err := l.lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	again()
	if len(l.byID) != 0 {
		t.Errorf("%d locks left", len(l.byID))
	}

	// A change keeps its turn until it is made, and the lock stays while
	// others wait for it.
	db := storetest.Open(t)
	accounts := NewStore(db, "")
	sessions, err := session.NewManager(sqlstore.Sessions(db.DB))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := token.NewManager[webapi.TokenScope](token.MustFormat("test", "at"), NewTokens(accounts))
	if err != nil {
		t.Fatal(err)
	}
	hasher, err := password.New()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := rbac.New(t.Context(), Policy(nil), accounts)
	if err != nil {
		t.Fatal(err)
	}
	users, err := NewUsers(accounts, hasher, sessions, tokens, engine)
	if err != nil {
		t.Fatal(err)
	}
	one := startChange(t, users, "a")
	one.wait(t)
	second := startChange(t, users, "a")
	second.queued(t, &users.turns, "a")
	one.finish()
	second.wait(t)
	third := startChange(t, users, "a")
	third.queued(t, &users.turns, "a")
	second.finish()
	third.wait(t)
	third.finish()
	if len(users.turns.byID) != 0 {
		t.Errorf("%d locks left", len(users.turns.byID))
	}
}

// heldChange is a change that stays in its turn until finish.
type heldChange struct {
	entered chan struct{}
	finish  func()
}

func startChange(t *testing.T, users *Users, id string) heldChange {
	t.Helper()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		err := users.withVersion(t.Context(), id, func(sqlusers.Account) error {
			close(entered)
			<-release
			return nil
		})
		// A test that failed ends with changes still waiting.
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	c := heldChange{entered: entered, finish: sync.OnceFunc(func() { close(release); <-done })}
	t.Cleanup(c.finish)
	return c
}

func (c heldChange) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("never got its turn")
	}
}

// queued waits until c waits behind the change that has the turn.
func (c heldChange) queued(t *testing.T, l *accountLocks, id string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		select {
		case <-c.entered:
			t.Fatal("got the turn while another change had it")
		default:
		}
		l.mu.Lock()
		a := l.byID[id]
		waits := a != nil && a.users == 2
		l.mu.Unlock()
		if waits {
			return
		}
	}
	t.Fatal("does not wait for the turn")
}
