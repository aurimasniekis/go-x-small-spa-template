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

// What the refusals below wrap, to tell them from other errors with their code:
// errors.Is finds any 401 equal to ErrAccessEnded and any 403 to ErrNotAllowed.
var (
	errAccessEnded = errors.New("the caller's access ended")
	errNotAllowed  = errors.New("the caller lost the permission")
)

// The refusals of a change whose caller may not make it any more.
var (
	ErrAccessEnded = apperr.Wrap(apperr.CodeUnauthenticated, errAccessEnded, "your session or API token is no longer valid; sign in again")
	ErrNotAllowed  = apperr.Wrap(apperr.CodeForbidden, errNotAllowed, "you no longer have the permission for this")
)

// Confirm checks, inside the transaction of a write, that the caller of a
// request may still make it: the session or token is valid, the account is
// enabled and it holds every permission in need. It answers ErrAccessEnded,
// ErrNotAllowed or the error that kept it from telling, and writes nothing.
type Confirm func(ctx context.Context, tx *sqlitedb.Tx, need []rbac.Permission) error

type (
	systemKey      struct{}
	confirmKey     struct{}
	requireKey     struct{}
	unconfirmedKey struct{}
)

// publicAdvice is for the one place where following the rest of the refusal
// does not help: a public operation has a rule and still requires nothing.
const publicAdvice = "in a public operation, which confirms nobody, check what is allowed yourself and mark the context with store.Unconfirmed"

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
// a write with a check of its own. It lets Tx write with or without a caller.
func Unconfirmed(ctx context.Context) context.Context {
	return context.WithValue(ctx, unconfirmedKey{}, true)
}

// Tx is the write transaction of the database. The context has to say whose
// write it is:
//
//   - a request's caller. Tx first confirms them, so that a change is stored
//     only while its caller may make it. It refuses to write for a caller it
//     cannot confirm, or for one that no permissions were required of.
//   - the server's own work, marked with System or Unconfirmed. It is the
//     plain transaction.
//
// Any other context is refused: a fresh one in a request's handler would
// write without asking.
//
// The embedded DB.Tx and Write ask nothing. They are for start-up and
// background work only.
//
// name is the audit action of a refusal.
func (s *Store) Tx(ctx context.Context, name string, fn func(*sqlitedb.Tx) error) error {
	check, err := s.Confirmation(ctx, name)
	if err != nil {
		return err
	}
	if check == nil {
		return s.DB.Tx(ctx, name, fn)
	}
	err = s.DB.Tx(ctx, name, func(tx *sqlitedb.Tx) error {
		if err := check(ctx, tx); err != nil {
			return err
		}
		return fn(tx)
	})
	s.Refused(ctx, name, err)
	return err
}

// Confirmation is the question Tx asks before it writes, for transactions that
// something else opens: call it first in each of them, then Refused with what
// came of them. It goes by the rule of Tx, so it is nil for the server's own
// work, and it fails for a context that Tx would refuse.
func (s *Store) Confirmation(ctx context.Context, name string) (func(context.Context, *sqlitedb.Tx) error, error) {
	if skip, _ := ctx.Value(unconfirmedKey{}).(bool); skip {
		return nil, nil
	}
	if _, asked := webapi.PrincipalFrom(ctx); !asked {
		// System does not stand in for a caller: a request that has one is
		// confirmed whoever is named as the actor.
		if system, _ := ctx.Value(systemKey{}).(bool); system {
			return nil, nil
		}
		return nil, fmt.Errorf("store: %s: the context does not say who writes: in a request, pass on the context of the operation "+
			"(httpapi.Add) or the one terralink.Allow returns; for the server's own work, mark it with store.System or store.Unconfirmed; "+
			publicAdvice, name)
	}
	confirm, _ := ctx.Value(confirmKey{}).(Confirm)
	need, required := ctx.Value(requireKey{}).([]rbac.Permission)
	if confirm == nil || !required {
		return nil, fmt.Errorf("store: %s: no way to tell whether the caller may make this change: declare the operation with "+
			"httpapi.Add and a rule, or in a TerraLink handler go on with the context terralink.Allow returns; "+publicAdvice, name)
	}
	return func(ctx context.Context, tx *sqlitedb.Tx) error { return confirm(ctx, tx, need) }, nil
}

// refusal is the reason a refused change is audited with, or "" when err is
// not a refusal of its caller, such as a 403 that the change itself gave.
func refusal(err error) string {
	switch {
	case errors.Is(err, errAccessEnded):
		return "access_ended"
	case errors.Is(err, errNotAllowed):
		return "permission_removed"
	}
	return ""
}

// Refused records a change that stored nothing because its caller may not make
// it, after its transaction was rolled back. It does nothing for another err.
// A change that was made in part is recorded with Change.Stopped instead.
func (s *Store) Refused(ctx context.Context, action string, err error) {
	reason := refusal(err)
	if reason == "" {
		return
	}
	kind, _, _ := strings.Cut(action, ".")
	// The refusal stands when it cannot be recorded; the recorder logs that.
	_ = s.Audit.Record(ctx, audit.Event{Action: action, Outcome: audit.OutcomeDenied, Reason: reason, Target: audit.Target{Kind: kind}})
}
