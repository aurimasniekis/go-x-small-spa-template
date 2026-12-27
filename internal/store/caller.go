package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
)

// The refusals of a change whose caller may not make it any more.
var (
	ErrAccessEnded = apperr.New(apperr.CodeUnauthenticated, "your session or API token is no longer valid; sign in again")
	ErrNotAllowed  = apperr.New(apperr.CodeForbidden, "you no longer have the permission for this")
)

// Confirm checks, inside the transaction of a write, that the caller of a
// request may still make it: the session or token is valid, the account is
// enabled and it holds every permission in need. It answers ErrAccessEnded,
// ErrNotAllowed or the error that kept it from telling, and writes nothing.
type Confirm func(ctx context.Context, tx *sqlitedb.Tx, need []rbac.Permission) error

type (
	confirmKey     struct{}
	requireKey     struct{}
	unconfirmedKey struct{}
)

// WithConfirm returns ctx with the way to confirm its caller. Whatever
// authenticates a request adds it.
func WithConfirm(ctx context.Context, c Confirm) context.Context {
	return context.WithValue(ctx, confirmKey{}, c)
}

// Require returns ctx with the permissions its caller's changes need, on top
// of those required before. Without a permission the caller only has to be
// signed in still.
func Require(ctx context.Context, perms ...rbac.Permission) context.Context {
	have, _ := ctx.Value(requireKey{}).([]rbac.Permission)
	return context.WithValue(ctx, requireKey{}, append(append([]rbac.Permission{}, have...), perms...))
}

// Unconfirmed returns ctx for a write that is not a change the caller asks
// for: what the server records about work already done, a job of its own, or
// a write with a check of its own.
func Unconfirmed(ctx context.Context) context.Context {
	return context.WithValue(ctx, unconfirmedKey{}, true)
}

// Tx is the write transaction of the database. For a request with a caller it
// first confirms the caller, so that a change is stored only while its caller
// may make it. It refuses to write for a caller it cannot confirm, or for one
// that no permissions were required of. Without a caller, as at start-up, from
// the command line or in background work, it is the plain transaction.
//
// name is the audit action of a refusal.
func (s *Store) Tx(ctx context.Context, name string, fn func(*sqlitedb.Tx) error) error {
	_, asked := webapi.PrincipalFrom(ctx)
	if skip, _ := ctx.Value(unconfirmedKey{}).(bool); skip || !asked {
		return s.DB.Tx(ctx, name, fn)
	}
	confirm, _ := ctx.Value(confirmKey{}).(Confirm)
	need, required := ctx.Value(requireKey{}).([]rbac.Permission)
	if confirm == nil || !required {
		return fmt.Errorf("store: %s: no way to tell whether the caller may make this change", name)
	}
	err := s.DB.Tx(ctx, name, func(tx *sqlitedb.Tx) error {
		if err := confirm(ctx, tx, need); err != nil {
			return err
		}
		return fn(tx)
	})
	switch {
	case errors.Is(err, ErrAccessEnded):
		s.refused(ctx, name, "access_ended")
	case errors.Is(err, ErrNotAllowed):
		s.refused(ctx, name, "permission_removed")
	}
	return err
}

// refused records a refused change, after its transaction was rolled back.
func (s *Store) refused(ctx context.Context, action, reason string) {
	kind, _, _ := strings.Cut(action, ".")
	// The refusal stands when it cannot be recorded; the recorder logs that.
	_ = s.Audit.Record(ctx, audit.Event{Action: action, Outcome: audit.OutcomeDenied, Reason: reason, Target: audit.Target{Kind: kind}})
}
