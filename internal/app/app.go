// Package app wires the server together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/changefeed"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/httpmw"
	"github.com/aurimasniekis/go-x/httpserver"
	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/metrics"
	"github.com/aurimasniekis/go-x/outbox"
	"github.com/aurimasniekis/go-x/ratelimit"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/mcpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/modules"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/setup"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/terralink"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/webui"
)

const (
	maxBody         = 4 << 20
	minFreeBytes    = 512 << 20
	changesKept     = 50_000
	sessionLifetime = 30 * 24 * time.Hour
	sessionIdle     = 7 * 24 * time.Hour
	// apiTokenTTL is the lifetime of a token issued without one, apiTokenMaxTTL
	// the longest a client may ask for. The description of the sign-in API
	// states both, so they are set on it as well.
	apiTokenTTL    = 30 * 24 * time.Hour
	apiTokenMaxTTL = 365 * 24 * time.Hour
)

// App is the wired server.
type App struct {
	Store *store.Store
	Users *identity.Users
	Setup *setup.Service
	Jobs  *scheduler.Scheduler
	// Webhooks and Pulse are nil while their module is off.
	Webhooks *publish.Webhooks
	Pulse    *publish.Pulse
	// purgeDeliveries removes old webhook deliveries, also while the module is off.
	purgeDeliveries func(context.Context, time.Time, func(context.Context, *sqlitedb.Tx) error) (int64, int64, error)
	// API holds the registered operations; Document is what is published.
	API      huma.API
	Document *httpapi.Document

	cfg      config.Config
	log      *slog.Logger
	modules  []modules.Module // core and those that are on
	features map[string]bool
	sessions *session.Manager
	engine   *rbac.Engine
	cookie   session.Cookie // of the sessions
	auth     *webapi.API
	// signInDoc describes all of the sign-in API, whatever is configured.
	signInDoc []byte
	// rolePermissions returns what a role may do.
	rolePermissions func(rbac.Role) []rbac.Permission
	// tokenScope returns what an API token is limited to.
	tokenScope func(ctx context.Context, id string) ([]rbac.Permission, error)
	health     *health.Checker
	metrics    *metrics.Metrics // nil: off
	storage    *storage.Service
	relay      *outbox.Relay // nil: pulse is off
	mcp        *mcpapi.Server
	link       *link.Frozen
	recheck    time.Duration // of an open stream's session or token
	handler    http.Handler
	// addOperations is Options.addOperations.
	addOperations func(*httpapi.Operations)
	// addPermissions is Options.addPermissions.
	addPermissions []identity.Permission
	mgmt           http.Handler
	listener       net.Listener
}

// Options tune New.
type Options struct {
	Info buildinfo.Info
	Log  *slog.Logger
	// PasswordParams replaces the cost of password hashing, for tests.
	PasswordParams *password.Params
	// OIDC adds options to the single sign-on client; tests give the network
	// policy of a local identity provider here.
	OIDC []oidc.Option
	// Listener, when set, is what Run serves on instead of http.listen.
	Listener net.Listener
	// StreamRecheck replaces how often an open stream checks its session or
	// token again, for tests; 0 keeps go-x's 30 s.
	StreamRecheck time.Duration
	// wrapUsers stands between the sign-in API and the user store, for tests.
	wrapUsers func(*identity.Store) webapi.UserStore
	// addOperations declares more of the API after the modules', for tests.
	addOperations func(*httpapi.Operations)
	// addPermissions gives roles more than the modules do, for tests.
	addPermissions []identity.Permission
}

// New opens the database and wires every service. Close releases it.
func New(ctx context.Context, cfg config.Config, o Options) (*App, error) {
	if err := cfg.Features.Validate(); err != nil {
		return nil, err
	}
	// Before anything on disk is touched: a start that a setting stops must not
	// leave the database migrated.
	early := &App{cfg: cfg, log: o.Log, addPermissions: o.addPermissions}
	early.buildModules()
	if err := early.checkJITRole(); err != nil {
		return nil, err
	}
	kek, err := masterKey(cfg, o.Log)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, cfg.DatabasePath(), kek, o.Log, eventNames(), moduleMigrations()...)
	if err != nil {
		return nil, err
	}
	a := &App{Store: st, cfg: cfg, log: o.Log, listener: o.Listener, recheck: o.StreamRecheck,
		addOperations: o.addOperations, addPermissions: o.addPermissions}
	if err := a.wire(ctx, o); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return a, nil
}

func masterKey(cfg config.Config, log *slog.Logger) (keyring.KeyWrapper, error) {
	var key []byte
	var err error
	if cfg.Secrets.MasterKey.IsSet() {
		key, err = keyring.ParseKEK(cfg.Secrets.MasterKey.Value())
	} else {
		path := cfg.MasterKeyPath()
		_, missing := os.Stat(path)
		if key, err = keyring.DevKEKFile(path); err == nil {
			msg := "the master key is kept next to the data it protects; set secrets.master_key to keep it elsewhere"
			if missing != nil {
				msg = "created a master key; back it up, stored secrets cannot be read without it"
			}
			log.Warn(msg, "path", path)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	return keyring.NewLocalWrapper(key)
}

// buildModules sets the modules that are on and what GET /features says. New
// also calls it before the database is open, to learn the permissions.
func (a *App) buildModules() {
	// The first two are no modules: they tell the interface what happens to an
	// account that loses access, so that it says so before. Disabling, a new
	// password and a two-factor reset revoke API tokens for good, and disabling
	// or deleting turns off the webhooks the account added.
	// Change them together with accountFacts in web/src/main.tsx: the web says
	// what is written there, whatever is sent here.
	a.modules, a.features = []modules.Module{a.core()}, map[string]bool{"keeps_api_tokens": false, "stops_webhooks": true}
	for _, m := range a.optional() {
		if a.features[m.id] = m.on; m.on {
			a.modules = append(a.modules, m.build())
		}
	}
}

func (a *App) wire(ctx context.Context, o Options) error {
	a.buildModules()
	if err := a.wireAuth(ctx, o); err != nil {
		return err
	}
	if err := a.wirePublishing(ctx); err != nil {
		return err
	}
	if a.features["mcp"] {
		a.mcp = mcpapi.New(a.Store, a.log)
	}
	a.storage = storage.New(a.Store, a.cfg.Data.Dir, collect(a.modules, func(m modules.Module) []storage.Category { return m.Storage }))
	var err error
	if a.Jobs, err = scheduler.New(a.Store, a.log, collect(a.modules, func(m modules.Module) []scheduler.Job { return m.Jobs })...); err != nil {
		return err
	}
	a.health = health.New(health.WithLogger(a.log))
	a.health.MustAdd(append([]health.Check{
		{Name: "database", Required: true, Func: a.Store.Read().PingContext},
		health.DirWritable("data", a.cfg.Data.Dir),
		health.DiskSpace("disk", a.cfg.Data.Dir, minFreeBytes, 2),
	}, collect(a.modules, func(m modules.Module) []health.Check { return m.Checks })...)...)
	if a.features["metrics"] {
		if err := a.wireMetrics(o.Info); err != nil {
			return err
		}
	}
	return a.routes(o.Info)
}

// collect joins what every module brings.
func collect[T any](list []modules.Module, of func(modules.Module) []T) []T {
	out := []T{}
	for _, m := range list {
		out = append(out, of(m)...)
	}
	return out
}

func (a *App) permissions() []identity.Permission {
	return append(collect(a.modules, func(m modules.Module) []identity.Permission { return m.Permissions }), a.addPermissions...)
}

func (a *App) wireAuth(ctx context.Context, o Options) error {
	var opts []password.Option
	if o.PasswordParams != nil {
		opts = append(opts, password.WithParams(*o.PasswordParams))
	}
	hasher, err := password.New(opts...)
	if err != nil {
		return err
	}
	a.sessions, err = session.NewManager(sqlstore.Sessions(a.Store.DB),
		session.WithNamespace(config.Name), session.WithHasher(a.Store.Keys.Hasher(store.KeySession)),
		session.WithAbsolute(sessionLifetime), session.WithIdle(sessionIdle),
		session.WithRevocations(session.NewRevocations()))
	if err != nil {
		return err
	}
	users := identity.NewStore(a.Store, a.jitRole())
	tokens, err := token.NewManager[webapi.TokenScope](token.MustFormat(config.Ident(), "at"), identity.NewTokens(users),
		token.WithHasher(a.Store.Keys.Hasher(store.KeyAPIToken)))
	if err != nil {
		return err
	}
	a.tokenScope = func(ctx context.Context, id string) ([]rbac.Permission, error) {
		t, err := tokens.Get(ctx, id)
		return t.Scope.Permissions, err
	}
	engine, err := rbac.New(ctx, identity.Policy(a.permissions()), users, rbac.WithLogger(a.log))
	if err != nil {
		return err
	}
	a.engine, a.rolePermissions = engine, engine.RolePermissions
	// First, because its errors name the setting that is wrong.
	sso, err := a.ssoOptions(o.OIDC)
	if err != nil {
		return err
	}
	if a.Users, err = identity.NewUsers(users, hasher, a.sessions, tokens, engine); err != nil {
		return err
	}
	if err := a.bootstrap(ctx); err != nil {
		return err
	}
	throttle := ratelimit.NewBackoff(sqlstore.Backoff(a.Store.DB))
	a.Setup, err = setup.New(a.Users, throttle, httpmw.ClientIPFrom)
	if err != nil {
		return err
	}
	recovery, err := a.Store.Keys.MAC(store.KeyRecovery, []byte("recovery-codes"))
	if err != nil {
		return err
	}
	var signInUsers webapi.UserStore = users
	if o.wrapUsers != nil {
		signInUsers = o.wrapUsers(users)
	}
	conf := webapi.Config{
		PublicURL: a.cfg.PublicURL(), Users: signInUsers, Sessions: a.sessions, RBAC: engine, Domain: identity.Domain,
		RecoveryKey: recovery, Hasher: hasher,
	}
	if a.features["api_tokens"] {
		conf.Tokens = tokens // without it there are no token endpoints, and no token is accepted
	}
	a.cookie = session.Cookie{Name: httpapi.CookieName, Secure: strings.HasPrefix(a.cfg.PublicURL(), "https://"), MaxAge: sessionLifetime}
	a.auth, err = webapi.New(conf, append([]webapi.Option{
		webapi.WithPrefix(httpapi.Prefix + "/auth"), webapi.WithIssuer(config.Title), webapi.WithLogger(a.log),
		webapi.WithRecorder(a.Store.Audit), webapi.WithSealer(a.Store.Keys.Sealer(store.KeyTOTP)), webapi.WithThrottle(throttle),
		webapi.WithCookie(a.cookie),
		// A change of an account and a new session or token are not made
		// without their audit entry.
		webapi.WithStrictAudit(),
		webapi.WithClientIP(func(r *http.Request) netip.Addr { return httpmw.ClientIPFrom(r.Context()) }),
		webapi.WithLoopbackAlias(true), // localhost and 127.0.0.1 are the same installation
	}, append(signInOptions(), sso...)...)...)
	if err != nil {
		return err
	}
	// auth.OpenAPI lists only what this configuration serves. The published
	// document must not depend on it, so it comes from one with every part on,
	// which serves nothing.
	conf.Users, conf.Tokens = users, tokens
	all, err := webapi.New(conf, append(signInOptions(), webapi.WithPrefix(httpapi.Prefix+"/auth"),
		webapi.WithCookie(session.Cookie{Name: httpapi.CookieName}), // without the prefix of https
		webapi.WithOIDC(oidc.NewClient(nil)))...)                    // linking is listed with single sign-on only
	if err != nil {
		return err
	}
	a.signInDoc, err = all.OpenAPI()
	return err
}

// signInOptions are set on the served sign-in API and on the one that
// describes it, so that the document states the values the server uses.
func signInOptions() []webapi.Option {
	return []webapi.Option{webapi.WithTokenTTL(apiTokenTTL, apiTokenMaxTTL), webapi.WithSSOFlowParam(true)}
}

// bootstrap creates the first administrator from the configuration.
func (a *App) bootstrap(ctx context.Context) error {
	if !a.cfg.Bootstrap.Password.IsSet() {
		return nil
	}
	if any, err := a.Users.Any(ctx); err != nil || any {
		return err
	}
	u, err := a.Users.CreateFirst(store.System(ctx, "bootstrap"), identity.UserInput{
		Username: a.cfg.Bootstrap.Username, Password: a.cfg.Bootstrap.Password.Value(),
	})
	if err != nil {
		return fmt.Errorf("create first administrator: %w", err)
	}
	a.log.Info("created the first administrator", "username", u.Username)
	return nil
}

func (a *App) wirePublishing(ctx context.Context) error {
	types := collect(a.modules, func(m modules.Module) []publish.EventType { return m.Events })
	pub := publish.NewPublisher(a.Store, types)
	if a.features["pulse"] {
		p, err := publish.NewPulse(a.Store, a.log)
		if err != nil {
			return err
		}
		a.Pulse, a.relay, pub.Relay = p, p.Relay(), p.Relay()
	}
	hooks, err := publish.NewWebhooks(ctx, a.Store, types, a.log)
	if err != nil {
		return err
	}
	a.purgeDeliveries = hooks.Purge
	// Also while the module is off: its webhooks send again when it is back on.
	a.Users.OnAccountEnd(hooks.AccountEnded)
	if a.features["webhooks"] {
		a.Webhooks, pub.Webhooks = hooks, hooks
	}
	return nil
}

// URL is where browsers reach the server.
func (a *App) URL() string { return a.cfg.PublicURL() }

// notFound answers what no module serves. The interface must not: a client of
// the API would take its page for an answer.
func notFound(w http.ResponseWriter, r *http.Request) {
	_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeNotFound, "there is nothing at %s", r.URL.Path))
}

func (a *App) routes(info buildinfo.Info) error {
	proxies, err := httpmw.ParsePrefixes(a.cfg.HTTP.TrustedProxies...)
	if err != nil {
		return fmt.Errorf("http.trusted_proxies: %w", err)
	}
	api := http.NewServeMux()
	ops, err := httpapi.New(api, info.Version)
	if err != nil {
		return err
	}
	httpapi.AddCore(ops, httpapi.Core{Info: info, Store: a.Store, Users: a.Users, Setup: a.Setup, Health: a.health,
		Permissions: a.permissions(), Features: a.features})
	kinds := map[string]rbac.Permission{}
	for _, m := range a.modules {
		if m.Operations != nil {
			m.Operations(ops)
		}
		for kind, perm := range m.Kinds {
			kinds[kind] = perm
		}
	}
	if a.addOperations != nil {
		a.addOperations(ops)
	}
	if err := ops.Check(); err != nil {
		return err
	}
	a.API = ops.API()
	if a.Document, err = httpapi.NewDocument(a.API, a.signInDoc); err != nil {
		return err
	}
	a.Document.Mount(api)
	// The stream ends with the session or token that opened it, and when the
	// server begins to shut down.
	whileValid := a.auth.EndWithSession(webapi.WithRecheck(a.recheck))
	api.Handle("GET "+httpapi.Prefix+"/changes", httpapi.SignedIn().Guard(whileValid(untilDraining(a.changes(kinds)))))
	api.HandleFunc("/", notFound)
	authed := a.authenticate(api)

	mux := http.NewServeMux()
	mux.Handle(a.auth.Prefix()+"/", a.auth.Handler())
	mux.Handle(httpapi.Prefix+"/", authed)
	for _, p := range []string{"/api/", mcpapi.Path + "/", "/.well-known/"} {
		mux.HandleFunc(p, notFound)
	}
	if a.features["mcp"] {
		h, err := a.mcp.Build(a.API.OpenAPI(), authed, info.Version, whileValid)
		if err != nil {
			return err
		}
		// Only API tokens: a browser session cannot call tools.
		mux.Handle(mcpapi.Path, a.auth.Bearer()(h))
	} else {
		mux.HandleFunc(mcpapi.Path, notFound)
	}
	if a.features["terralink"] {
		h, err := a.terralinkHandler()
		if err != nil {
			return err
		}
		mux.Handle(terralink.Prefix+"/", h)
		mux.Handle(terralink.Discovery, h)
	} else {
		mux.HandleFunc(terralink.Prefix+"/", notFound)
	}
	a.mgmt = http.NotFoundHandler()
	mgmt := http.NewServeMux()
	for _, m := range []*http.ServeMux{mux, mgmt} {
		m.Handle("GET /healthz", a.health.Liveness())
		m.Handle("GET /readyz", a.health.Readiness())
	}
	if a.metrics != nil {
		mux.Handle("GET /metrics", a.authenticate(httpapi.Can(identity.SystemRead).Guard(a.metrics.Handler())))
		mgmt.Handle("GET /metrics", a.metrics.Handler())
	} else {
		mux.HandleFunc("/metrics", notFound)
	}
	a.mgmt = httpmw.Chain(httpmw.Recover(a.log, nil))(mgmt)
	ui, err := webui.Handler()
	if err != nil {
		return err
	}
	mux.Handle("/", ui)

	chain := []func(http.Handler) http.Handler{
		httpmw.RequestID(httpmw.RequestIDConfig{}),
		httpmw.Resolver{Trusted: proxies}.Middleware,
		httpmw.AccessLog(httpmw.AccessLogConfig{Logger: a.log}),
	}
	if a.metrics != nil {
		chain = append(chain, a.metrics.HTTPMiddleware)
	}
	a.handler = httpmw.Chain(append(chain,
		httpmw.Recover(a.log, nil),
		httpmw.SecurityHeaders(httpmw.SecurityConfig{CSP: func(*http.Request, string) string { return "" }}), // the interface sends its own
		httpmw.NoStore("/api"),
		httpmw.WriteProgress(),
		httpmw.LimitBody(maxBody, nil),
		auditMeta,
	)...)(mux)
	return nil
}

func (a *App) terralinkHandler() (http.Handler, error) {
	add := []func(*link.Link) error{terralink.Settings(a.Store, collect(a.modules, func(m modules.Module) []settings.Raw { return m.Settings }), a.log,
		func(section string) {
			if section == settings.Pulse.Name() && a.Pulse != nil {
				a.Pulse.Reconfigured()
			}
		})}
	for _, m := range a.modules {
		if m.TerraLink != nil {
			add = append(add, m.TerraLink)
		}
	}
	var err error
	if a.link, err = terralink.New(add...); err != nil {
		return nil, err
	}
	open, err := terralink.Handler(a.link, a.log)
	if err != nil {
		return nil, err
	}
	// Terraform sends a token and no cookies: without one the Link answers
	// in its own protocol, not with the browser's sign-in checks.
	bearer := a.auth.Bearer()(a.confirming(open))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			open.ServeHTTP(w, r)
			return
		}
		bearer.ServeHTTP(w, r)
	}), nil
}

// authenticate uses the API token when a Bearer one is sent and the session
// otherwise, and makes the caller the audit actor.
func (a *App) authenticate(next http.Handler) http.Handler {
	return a.auth.Authenticate()(a.confirming(next))
}

func auditMeta(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(audit.WithMeta(r.Context(), audit.Meta{
			RequestID: httpmw.RequestIDFrom(r.Context()), IP: httpmw.ClientIPFrom(r.Context()), UserAgent: r.UserAgent(), Via: "http",
		})))
	})
}

// untilDraining ends a stream when the server begins to shut down, which
// would otherwise wait for it: the client reconnects and resumes.
func untilDraining(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := httpserver.StreamContext(r.Context())
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Handler is the whole HTTP application.
func (a *App) Handler() http.Handler { return a.handler }

// Link is the TerraLink Link, or nil while the module is off.
func (a *App) Link() *link.Frozen { return a.link }

// ManagementHandler serves /metrics, /healthz and /readyz without
// authentication; Run mounts it on http.management_listen.
func (a *App) ManagementHandler() http.Handler { return a.mgmt }

// Run serves until ctx ends, then drains: streams end, requests finish and
// background work stops before it returns.
func (a *App) Run(ctx context.Context) error {
	cfg := httpserver.Config{Addr: a.cfg.HTTP.Listen, Logger: a.log}
	if a.cfg.HTTP.TLSCert != "" {
		cert, err := httpserver.NewCertReloader(a.cfg.HTTP.TLSCert, a.cfg.HTTP.TLSKey, httpserver.WithCertLogger(a.log))
		if err != nil {
			return err
		}
		cfg.TLS = cert.TLSConfig()
	}
	group := &httpserver.Group{Logger: a.log}
	srv := httpserver.New(a.handler, cfg)
	if a.listener != nil {
		group.AddListener("api", srv, a.listener)
	} else {
		group.Add("api", srv)
	}
	if a.cfg.HTTP.ManagementListen != "" {
		group.Add("management", httpserver.New(a.mgmt, httpserver.Config{Addr: a.cfg.HTTP.ManagementListen, Logger: a.log}))
	}
	if err := a.offerSetup(); err != nil {
		return err
	}
	if err := group.Listen(ctx); err != nil {
		return err
	}
	stop := a.StartJobs(ctx)
	defer stop()
	a.health.MarkReady()
	a.log.Info("ready", "url", a.cfg.PublicURL(), "listen", group.Addr("api").String())
	context.AfterFunc(ctx, a.health.MarkStopping)
	return group.Run(ctx)
}

// StartJobs starts the background work. The function it returns stops it and
// waits until it did; so does the end of ctx, without the waiting.
func (a *App) StartJobs(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, m := range a.modules {
		// As for a scheduled job: what a worker writes is the server's own.
		as := store.System(ctx, m.ID)
		for _, work := range m.Workers {
			wg.Go(func() { work(as) })
		}
	}
	wg.Go(func() {
		if err := a.Jobs.Run(ctx); err != nil {
			a.log.Error("run background jobs", "error", err)
		}
	})
	a.Jobs.Ready(ctx)
	return func() {
		cancel()
		wg.Wait()
	}
}

// offerSetup logs the token for the setup page while no user exists. Whoever
// reads the log can already do everything to the server, so it is the right
// place to prove that. NewToken checks for users itself, so an account that
// appears at any moment before the token is made closes setup without an error.
func (a *App) offerSetup() error {
	token, err := a.Setup.NewToken()
	if errors.Is(err, identity.ErrSetUp) {
		return nil
	}
	if err != nil {
		return err
	}
	a.log.Warn("no user exists: open the setup page and enter this one-time token to create the first administrator",
		"url", a.cfg.PublicURL()+"/setup", "setup_token", token)
	return nil
}

func (a *App) housekeeping(ctx context.Context) error {
	_, err := sqlstore.Purge(ctx, a.Store.DB, time.Now(), sqlstore.PurgeOptions{})
	latest, lerr := changefeed.Latest(ctx, a.Store.Read())
	if lerr == nil && latest > changesKept {
		_, lerr = changefeed.Prune(ctx, a.Store.Write(), latest-changesKept)
	}
	return errors.Join(err, lerr)
}

// retain removes what the retention settings say is due, also of modules that
// are off now.
func (a *App) retain(ctx context.Context) error {
	keep, err := settings.Retention.Get(ctx, a.Store.Read())
	if err != nil {
		return err
	}
	now := time.Now()
	var errs []error
	if keep.MCPDays > 0 {
		_, err := a.Store.Write().ExecContext(ctx, `DELETE FROM mcp_calls WHERE at < ?`, now.AddDate(0, 0, -keep.MCPDays).UnixMilli())
		errs = append(errs, err)
	}
	if keep.DeliveriesDays > 0 {
		_, _, err := a.purgeDeliveries(ctx, now.AddDate(0, 0, -keep.DeliveriesDays), nil)
		errs = append(errs, err)
	}
	if keep.DeliveriesDays > 0 && a.relay != nil {
		_, err := a.relay.Purge(ctx, time.Duration(keep.DeliveriesDays)*24*time.Hour)
		errs = append(errs, err)
	}
	if keep.AuditDays > 0 {
		_, err := a.Store.Chain.Prune(ctx, now.AddDate(0, 0, -keep.AuditDays))
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Close releases the database. Stop the background work first.
func (a *App) Close() error {
	if a.Pulse != nil {
		a.Pulse.Close()
	}
	return a.Store.Close()
}
