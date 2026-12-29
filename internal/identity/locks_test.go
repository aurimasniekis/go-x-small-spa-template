package identity

import (
	"context"
	"errors"
	"testing"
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
}
