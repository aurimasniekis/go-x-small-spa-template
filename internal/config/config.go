// Package config holds the bootstrap configuration: what the server needs
// before it can open its database. Everything else is stored in the database
// and managed through the API.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/aurimasniekis/go-x/config"
)

// The product's names. Everything that shows or derives a name reads it here.
const (
	// Name is the binary and the start of the names of event types, webhook
	// headers and backup files.
	Name = "starter"
	// Title is the name people see.
	Title = "Starter"
	// Description is one sentence about the product, for the API document.
	Description = "A small self-hosted application."
	// EnvPrefix starts every environment variable of the server.
	EnvPrefix = "STARTER"
)

// Ident is Name without dashes, for places that allow only letters and digits:
// the metric namespace, API tokens, the session cookie and the TerraLink Link.
func Ident() string { return strings.ReplaceAll(Name, "-", "") }

// Config is the server's bootstrap configuration.
type Config struct {
	HTTP      HTTP      `yaml:"http"`
	Data      Data      `yaml:"data"`
	Secrets   Secrets   `yaml:"secrets"`
	Log       Log       `yaml:"log"`
	Bootstrap Bootstrap `yaml:"bootstrap"`
	Auth      Auth      `yaml:"auth"`
	Features  Features  `yaml:"features"`
}

// Features turns the optional modules on and off. A module that is off has no
// routes, no jobs and no permissions; its tables and their rows stay.
type Features struct {
	Users     bool `yaml:"users" default:"true" desc:"User administration. Off: accounts are made by bootstrap, setup, create-admin and single sign-on only."`
	APITokens bool `yaml:"api_tokens" default:"true" desc:"Personal API tokens. mcp and terralink need them."`
	Audit     bool `yaml:"audit" default:"true" desc:"Reading and verifying the audit log. Events are recorded even when it is off."`
	Storage   bool `yaml:"storage" default:"true" desc:"The storage overview and cleanup."`
	Jobs      bool `yaml:"jobs" default:"true" desc:"Watching and starting background jobs. The jobs themselves run even when it is off."`
	MCP       bool `yaml:"mcp" default:"false" desc:"The MCP server at /mcp, which offers the API's operations as tools."`
	Pulse     bool `yaml:"pulse" default:"false" desc:"Publishing events to Pulse."`
	Webhooks  bool `yaml:"webhooks" default:"false" desc:"Posting events to webhooks."`
	TerraLink bool `yaml:"terralink" default:"true" desc:"Managing the server with Terraform through TerraLink."`
	Metrics   bool `yaml:"metrics" default:"true" desc:"Prometheus metrics at /metrics."`
	// example:begin
	Example bool `yaml:"example" default:"true" desc:"The example module (resources)."`
	// example:end
}

// Validate checks that every module has what it needs.
func (f Features) Validate() error {
	var errs []error
	for _, m := range []struct {
		name string
		on   bool
	}{{"mcp", f.MCP}, {"terralink", f.TerraLink}} {
		if m.on && !f.APITokens {
			errs = append(errs, fmt.Errorf("features.%s: needs features.api_tokens; turn both on or both off", m.name))
		}
	}
	return errors.Join(errs...)
}

// AllFeatures turns every module on.
func AllFeatures() Features {
	return Features{
		Users: true, APITokens: true, Audit: true, Storage: true, Jobs: true, MCP: true, Pulse: true, Webhooks: true, TerraLink: true, Metrics: true,
		// example:begin
		Example: true,
		// example:end
	}
}

// HTTP configures the listener.
type HTTP struct {
	Listen           string   `yaml:"listen" default:"127.0.0.1:8090" desc:"Address to listen on."`
	ExternalURL      string   `yaml:"external_url" desc:"Origin browsers and API clients use, such as https://app.example.com. Default: http:// and the listen address."`
	TrustedProxies   []string `yaml:"trusted_proxies" desc:"Addresses or prefixes of reverse proxies whose X-Forwarded-For is believed."`
	TLSCert          string   `yaml:"tls_cert" desc:"PEM certificate file; enables HTTPS together with tls_key."`
	TLSKey           string   `yaml:"tls_key" desc:"PEM private key file."`
	ManagementListen string   `yaml:"management_listen" desc:"Address of a second, plain-HTTP listener that serves /metrics without authentication, plus /healthz and /readyz. Empty: none. Keep it on a private network."`
}

// Data configures where state is kept.
type Data struct {
	Dir      string `yaml:"dir" default:"data" desc:"Directory of the database, the generated master key, snapshots and backups."`
	Database string `yaml:"database" desc:"SQLite file. Default: starter.db in the data directory."`
}

// Secrets configures encryption at rest.
type Secrets struct {
	MasterKey config.Secret `yaml:"master_key" desc:"Base64 key of 32 bytes that encrypts stored secrets. Default: the file master.key in the data directory, created on first start."`
}

// Log configures logging.
type Log struct {
	Level  string `yaml:"level" default:"info" desc:"debug, info, warn or error."`
	Format string `yaml:"format" default:"json" desc:"json or text."`
}

// Bootstrap creates the first administrator while no user exists.
type Bootstrap struct {
	Username string        `yaml:"username" default:"admin" desc:"Name of the first administrator."`
	Password config.Secret `yaml:"password" desc:"Password of the first administrator. Used only while no user exists. Without it the server logs a one-time token for the setup page."`
}

// Auth configures sign-in beyond local passwords.
type Auth struct {
	OIDC OIDC `yaml:"oidc"`
}

// Provisioning modes of single sign-on.
const (
	// ProvisionLink signs in only identities a user linked to their account.
	ProvisionLink = "link"
	// ProvisionJIT also creates an account on the first sign-in of an
	// unknown identity that passes the JIT rules.
	ProvisionJIT = "jit"
)

// providerIDPattern is what go-x auth/webapi accepts as a provider ID: it is
// part of the callback path.
var providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// OIDC configures single sign-on through one OpenID Connect provider. It is
// on when the issuer is set.
type OIDC struct {
	ID                  string        `yaml:"id" default:"sso" desc:"Provider ID, part of the callback URL <external_url>/api/v1/auth/sso/<id>/callback."`
	Issuer              string        `yaml:"issuer" desc:"Issuer URL of the OpenID Connect provider, such as https://id.example.com; turns single sign-on on. A trailing slash is removed."`
	ClientID            string        `yaml:"client_id" desc:"Client ID registered at the provider."`
	ClientSecret        config.Secret `yaml:"client_secret" desc:"Client secret registered at the provider."`
	Label               string        `yaml:"label" default:"Single sign-on" desc:"Text of the sign-in button."`
	Scopes              []string      `yaml:"scopes" default:"openid,email,profile" desc:"Scopes to request; openid is always added."`
	Provisioning        string        `yaml:"provisioning" default:"link" desc:"link: only identities linked to an account sign in. jit: an unknown identity that passes email_domains and groups gets a new account with jit_role. With jit, deleting an account does not keep out somebody who may still sign in at the identity provider; disabling it does."`
	JITRole             string        `yaml:"jit_role" default:"viewer" desc:"Role of accounts created by provisioning=jit. It cannot be a role that may manage users, such as admin: the server does not start then."`
	EmailDomains        []string      `yaml:"email_domains" desc:"With provisioning=jit: e-mail domains (of a verified address) allowed to get an account."`
	Groups              []string      `yaml:"groups" desc:"With provisioning=jit: groups (the groups claim) of which a new account must have one."`
	RequireSecondFactor bool          `yaml:"require_second_factor" desc:"Ask users who turned on two-factor authentication for their code after a single sign-on too."`
	AllowPrivateNetwork bool          `yaml:"allow_private_network" desc:"Allow the provider on a private or loopback address. Default: public addresses only."`
}

// Enabled reports whether single sign-on is configured.
func (o OIDC) Enabled() bool { return strings.TrimSpace(o.Issuer) != "" }

// Mode returns the provisioning mode, link when none is set.
func (o OIDC) Mode() string { return cmp.Or(o.Provisioning, ProvisionLink) }

// Role returns the role of provisioned accounts, viewer when none is set.
func (o OIDC) Role() string { return cmp.Or(o.JITRole, "viewer") }

// ProviderID returns the provider ID, "sso" when none is set.
func (o OIDC) ProviderID() string { return cmp.Or(o.ID, "sso") }

// IssuerURL returns the issuer without a trailing slash.
func (o OIDC) IssuerURL() string { return strings.TrimRight(strings.TrimSpace(o.Issuer), "/") }

// Validate checks the section.
func (o OIDC) Validate() error {
	var errs []error
	add := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("auth.oidc."+key+": "+format, args...))
	}
	if o.Mode() != ProvisionLink && o.Mode() != ProvisionJIT {
		add("provisioning", "%q is neither link nor jit", o.Provisioning)
	}
	if !o.Enabled() {
		if o.ClientID != "" || o.ClientSecret.IsSet() {
			add("issuer", "required with a client ID or secret")
		}
		return errors.Join(errs...)
	}
	if u, err := url.Parse(o.IssuerURL()); err != nil || u.Host == "" || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		add("issuer", "%q is not an https URL without query or fragment", o.Issuer)
	}
	if !providerIDPattern.MatchString(o.ProviderID()) {
		add("id", "%q must be lower-case letters, digits, - and _ (at most 32)", o.ID)
	}
	if strings.TrimSpace(o.ClientID) == "" {
		add("client_id", "required with an issuer")
	}
	if strings.TrimSpace(o.ClientSecret.Value()) == "" {
		add("client_secret", "required with an issuer (set %s_AUTH_OIDC_CLIENT_SECRET or %s_AUTH_OIDC_CLIENT_SECRET_FILE)", EnvPrefix, EnvPrefix)
	}
	if o.Mode() == ProvisionLink && (len(o.EmailDomains) > 0 || len(o.Groups) > 0) {
		add("provisioning", "email_domains and groups restrict provisioning=jit only; with link they would restrict nothing")
	}
	return errors.Join(errs...)
}

// DatabasePath returns the SQLite file.
func (c Config) DatabasePath() string {
	return cmp.Or(c.Data.Database, filepath.Join(c.Data.Dir, Name+".db"))
}

// BackupDir returns where the backup command writes by default.
func (c Config) BackupDir() string { return filepath.Join(c.Data.Dir, "backups") }

// MasterKeyPath returns the file the master key is kept in when none is
// configured.
func (c Config) MasterKeyPath() string { return filepath.Join(c.Data.Dir, "master.key") }

// PublicURL returns the origin clients use, without a trailing slash.
func (c Config) PublicURL() string {
	if c.HTTP.ExternalURL != "" {
		return strings.TrimRight(c.HTTP.ExternalURL, "/")
	}
	scheme := "http"
	if c.HTTP.TLSCert != "" {
		scheme = "https"
	}
	host := c.HTTP.Listen
	if strings.HasPrefix(host, ":") {
		host = "localhost" + host
	}
	return scheme + "://" + host
}

// Validate implements the check that runs after loading.
func (c Config) Validate() error {
	var errs []error
	if c.HTTP.ExternalURL != "" {
		u, err := url.Parse(c.HTTP.ExternalURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.Trim(u.Path, "/") != "" {
			errs = append(errs, fmt.Errorf("http.external_url: %q is not an http(s) origin", c.HTTP.ExternalURL))
		}
	}
	if (c.HTTP.TLSCert == "") != (c.HTTP.TLSKey == "") {
		errs = append(errs, errors.New("http.tls_cert and http.tls_key must be set together"))
	}
	errs = append(errs, c.Features.Validate(), c.Auth.OIDC.Validate())
	if c.Auth.OIDC.Enabled() && strings.TrimSpace(c.HTTP.ExternalURL) == "" {
		errs = append(errs, errors.New("http.external_url: required with auth.oidc, the provider redirects the browser back to <external_url>/api/v1/auth/sso/<id>/callback"))
	}
	return errors.Join(errs...)
}

// Load reads the configuration from a YAML file, the environment and flags.
func Load(path string, optional bool, flags map[string]string) (*config.Loaded[Config], error) {
	return config.Load[Config](config.Options{
		Path: path, FileOptional: optional, Prefix: EnvPrefix, Flags: flags,
		AllowEnv: []string{EnvPrefix + "_CONFIG"},
	})
}
