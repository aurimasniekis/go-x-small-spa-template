package identity

import (
	"context"
	"sync"
)

// accountLocks lets the changes of one account take turns. Those of different
// accounts do not wait for each other. The zero value is ready to use.
type accountLocks struct {
	mu   sync.Mutex
	byID map[string]*accountLock
}

type accountLock struct {
	turn chan struct{}
	// users hold the lock or wait for it. The last one removes it.
	users int
}

// lock waits for the turn of the account, or until ctx ends. Call unlock when
// the change is made, also after a panic.
func (l *accountLocks) lock(ctx context.Context, id string) (unlock func(), err error) {
	l.mu.Lock()
	a := l.byID[id]
	if a == nil {
		if l.byID == nil {
			l.byID = map[string]*accountLock{}
		}
		a = &accountLock{turn: make(chan struct{}, 1)}
		l.byID[id] = a
	}
	a.users++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if a.users--; a.users == 0 {
			delete(l.byID, id)
		}
	}
	select {
	case a.turn <- struct{}{}:
		return func() { <-a.turn; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
