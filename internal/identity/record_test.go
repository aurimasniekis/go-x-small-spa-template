package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/auth/webapi/webapitest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// The account writes store the event of their request in their transaction.
func TestStoreChangeRecord(t *testing.T) {
	webapitest.RunChangeRecord(t, func(t *testing.T) webapitest.Seeder { return newSeeded(t) })
}

// A revocation is recorded in its own transaction, and only when it ended
// something.
func TestTokenRevokeRecord(t *testing.T) {
	s := newSeeded(t)
	s.Add(webapi.User{ID: "u1", Username: "alice"})
	tokens := identity.NewTokens(s.Store)
	ctx := t.Context()
	now := time.Now()
	r := token.Record[webapi.TokenScope]{ID: "tok_1", OwnerID: "u1", Name: "one", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := tokens.Insert(ctx, r, []byte("digest")); err != nil {
		t.Fatal(err)
	}
	calls := 0
	recorded := webapi.ContextWithChangeRecord(ctx, func(context.Context, session.TxQuerier, webapi.Stored) error {
		calls++
		return nil
	})
	for range 2 {
		if err := tokens.Revoke(recorded, r.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("recorded %d times for one revocation", calls)
	}
}

// RevokeReport confirms who asks and records the revocation, as Revoke does,
// and says whether it ended something.
func TestTokenRevokeReport(t *testing.T) {
	s := newSeeded(t)
	s.Add(webapi.User{ID: "u1", Username: "alice"})
	tokens := identity.NewTokens(s.Store)
	now := time.Now()
	r := token.Record[webapi.TokenScope]{ID: "tok_1", OwnerID: "u1", Name: "one", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := tokens.Insert(t.Context(), r, []byte("digest")); err != nil {
		t.Fatal(err)
	}
	ended := errors.New("the session has ended")
	refused := webapi.ContextWithChangeCheck(t.Context(), func(context.Context, session.Querier, webapi.User) error { return ended })
	if revoked, err := tokens.RevokeReport(refused, r.ID, now); revoked || !errors.Is(err, ended) {
		t.Errorf("without a session: %t, %v", revoked, err)
	}
	unrecorded := errors.New("no audit log")
	failing := webapi.ContextWithChangeRecord(t.Context(), func(context.Context, session.TxQuerier, webapi.Stored) error { return unrecorded })
	if revoked, err := tokens.RevokeReport(failing, r.ID, now); revoked || !errors.Is(err, unrecorded) {
		t.Errorf("without a record: %t, %v", revoked, err)
	}
	for _, want := range []bool{true, false} {
		if revoked, err := tokens.RevokeReport(t.Context(), r.ID, now); err != nil || revoked != want {
			t.Errorf("revoked %t, %v, want %t", revoked, err, want)
		}
	}
	if revoked, err := tokens.RevokeReport(t.Context(), "tok_unknown", now); revoked || !errors.Is(err, token.ErrNotFound) {
		t.Errorf("an unknown token: %t, %v", revoked, err)
	}
}
