package app

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/modules"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
)

// Retain runs the retention job once.
func Retain(ctx context.Context, a *App) error { return a.retain(ctx) }

// APITokenLifetimes are the lifetimes the sign-in API is configured with.
func APITokenLifetimes() (def, most time.Duration) { return apiTokenTTL, apiTokenMaxTTL }

// OfferSetup runs the start's offer of the setup token.
func OfferSetup(a *App) error { return a.offerSetup() }

// EventNames are the events the migrations are given.
func EventNames() []string { return eventNames() }

// ModuleEvents are the events of the modules that are on.
func ModuleEvents(a *App) (names []string) {
	for _, m := range a.modules {
		for _, e := range m.Events {
			names = append(names, e.Name)
		}
	}
	return names
}

// Storage is what the storage page's operations call.
func Storage(a *App) *storage.Service { return a.storage }

// RedefineRoles lets a test change what a role means on a running server, for
// change streams only: define replaces a role's permissions, and nil brings
// back its own. Call RedefineRoles before a stream opens.
func RedefineRoles(a *App) (define func(rbac.Role, []rbac.Permission)) {
	var mu sync.Mutex
	changed, original := map[rbac.Role][]rbac.Permission{}, a.rolePermissions
	a.rolePermissions = func(r rbac.Role) []rbac.Permission {
		mu.Lock()
		defer mu.Unlock()
		if p := changed[r]; p != nil {
			return p
		}
		return original(r)
	}
	return func(r rbac.Role, p []rbac.Permission) {
		mu.Lock()
		defer mu.Unlock()
		changed[r] = p
	}
}

// SetJobs replaces the server's jobs; its metrics hear of them as of its own.
// Call it before the server starts its background work.
func SetJobs(a *App, list ...scheduler.Job) error {
	s, err := scheduler.New(a.Store, a.log, list...)
	if err != nil {
		return err
	}
	s.Observe, a.Jobs = a.Jobs.Observe, s
	return nil
}

// AddWorker gives the server a module with a worker. Call it before the
// background work starts.
func AddWorker(a *App, id string, work func(context.Context)) {
	a.modules = append(a.modules, modules.Module{ID: id, Workers: []func(context.Context){work}})
}

// WrapUsers puts wrap between the sign-in API and the user store.
func WrapUsers(o *Options, wrap func(*identity.Store) webapi.UserStore) { o.wrapUsers = wrap }

// AddOperations declares more of the API as the server starts.
func AddOperations(o *Options, add func(*httpapi.Operations)) { o.addOperations = add }

// AddPermissions gives roles more than the modules do.
func AddPermissions(o *Options, add ...identity.Permission) { o.addPermissions = add }

// OnlyAuthenticate signs a request in and nothing more.
func OnlyAuthenticate(a *App) func(http.Handler) http.Handler { return a.auth.Authenticate() }

// Authenticate signs a request in as the server does.
func Authenticate(a *App) func(http.Handler) http.Handler { return a.authenticate }

// Sessions is the server's session manager.
func Sessions(a *App) *session.Manager { return a.sessions }

// FailTokenScope makes the look up of what a token is limited to fail.
func FailTokenScope(a *App, err error) {
	a.tokenScope = func(context.Context, string) ([]rbac.Permission, error) { return nil, err }
}
