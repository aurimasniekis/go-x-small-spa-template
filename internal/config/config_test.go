package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

func load(t *testing.T, yaml string) (config.Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(path, false, nil)
	if err != nil {
		return config.Config{}, err
	}
	return l.Config, nil
}

func TestDefaults(t *testing.T) {
	l, err := config.Load(filepath.Join(t.TempDir(), "missing.yaml"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config
	f := c.Features
	if !f.Users || !f.APITokens || !f.Audit || !f.Storage || !f.Jobs || !f.TerraLink || !f.Metrics || f.MCP || f.Pulse || f.Webhooks {
		t.Errorf("default features: %+v", f)
	}
	if !strings.HasPrefix(c.HTTP.Listen, "127.0.0.1:") || c.PublicURL() != "http://"+c.HTTP.Listen {
		t.Errorf("listens on %s as %s", c.HTTP.Listen, c.PublicURL())
	}
}

func TestSources(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(secret, []byte("from a file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvPrefix+"_HTTP_LISTEN", ":9000")
	t.Setenv(config.EnvPrefix+"_FEATURES_MCP", "true")
	t.Setenv(config.EnvPrefix+"_BOOTSTRAP_PASSWORD_FILE", secret)
	c, err := load(t, "http:\n  listen: 127.0.0.1:1\nlog:\n  level: debug\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTP.Listen != ":9000" || !c.Features.MCP || c.Log.Level != "debug" || c.Bootstrap.Password.Value() != "from a file" {
		t.Errorf("loaded %+v", c)
	}
	if c.PublicURL() != "http://localhost:9000" {
		t.Errorf("public URL %s", c.PublicURL())
	}
	if strings.Contains(c.Bootstrap.Password.String(), "file") {
		t.Error("the password prints")
	}
}

func TestInvalid(t *testing.T) {
	for name, tt := range map[string]struct{ yaml, want string }{
		"unknown key":          {"htpp: {}\n", "htpp"},
		"path in the URL":      {"http:\n  external_url: https://example.com/app\n", "external_url"},
		"certificate only":     {"http:\n  tls_cert: a.pem\n", "tls_key"},
		"mcp without tokens":   {"features:\n  mcp: true\n  api_tokens: false\n  terralink: false\n", "features.mcp"},
		"terralink no tokens":  {"features:\n  api_tokens: false\n", "features.terralink"},
		"sso without a client": {"http:\n  external_url: https://a.example\nauth:\n  oidc:\n    issuer: https://id.example.com\n", "client_id"},
		"sso over http":        {"http:\n  external_url: https://a.example\nauth:\n  oidc:\n    issuer: http://id.example.com\n", "issuer"},
		"sso without a URL":    {"auth:\n  oidc:\n    issuer: https://id.example.com\n", "external_url"},
		"sso client no issuer": {"auth:\n  oidc:\n    client_id: x\n", "issuer"},
	} {
		if _, err := load(t, tt.yaml); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error about %s", name, err, tt.want)
		}
	}
}
