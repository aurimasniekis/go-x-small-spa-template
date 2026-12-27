package app_test

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/buildinfo"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

func devVersion(o *app.Options) { o.Info = buildinfo.Info{Version: "dev"} }

func openAPIFile(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOpenAPIIsCurrent(t *testing.T) {
	s := apptest.NewWith(t, devVersion)
	if !bytes.Equal(openAPIFile(t), s.Document.YAML) {
		t.Error("api/openapi.yaml differs from what the server serves; run make gen")
	}
}

func getDocument(t *testing.T, s *apptest.Server, name, kind string) []byte {
	t.Helper()
	res := s.Anonymous().Do(t.Context(), http.MethodGet, "/api/v1/"+name, nil, nil)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != kind {
		t.Fatalf("%s: %d %s %v", name, res.StatusCode, res.Header.Get("Content-Type"), err)
	}
	return b
}

var signInOperations = []string{"authMe", "authIssueToken", "authSSOCallback", "authLinkIdentity", "authUnlinkIdentity"} //nolint:gochecknoglobals // constant

// The server serves the file, with every endpoint of the sign-in API, although
// single sign-on is not configured.
func TestServedOpenAPI(t *testing.T) {
	s := apptest.NewWith(t, devVersion)
	get := func(name, kind string) []byte { return getDocument(t, s, name, kind) }
	file := openAPIFile(t)
	if !bytes.Equal(get("openapi.yaml", "application/openapi+yaml"), file) {
		t.Error("the served document differs from api/openapi.yaml")
	}
	for _, id := range signInOperations {
		if !strings.Contains(string(file), "operationId: "+id+"\n") {
			t.Errorf("no operation %s", id)
		}
	}
	for name, want := range map[string]string{"openapi.json": `"openapi":"3.1.0"`, "openapi-3.0.json": `"openapi":"3.0.3"`} {
		if doc := string(get(name, "application/openapi+json")); !strings.Contains(doc, want) || !strings.Contains(doc, `"/auth/me"`) {
			t.Errorf("%s lacks %s or the sign-in API", name, want)
		}
	}
	if doc := string(get("openapi-3.0.yaml", "application/openapi+yaml")); !strings.Contains(doc, "/auth/me:") || strings.Contains(doc, `- "null"`) {
		t.Error("openapi-3.0.yaml lacks the sign-in API or still has 3.1 null types")
	}
}

// The sign-in API is described as a whole also while a part of it is off.
func TestOpenAPIWithoutAPITokens(t *testing.T) {
	s := apptest.New(t, func(c *config.Config) {
		c.Features.APITokens, c.Features.MCP, c.Features.TerraLink = false, false, false
	})
	doc := string(getDocument(t, s, "openapi.yaml", "application/openapi+yaml"))
	for _, id := range signInOperations {
		if !strings.Contains(doc, "operationId: "+id+"\n") {
			t.Errorf("no operation %s", id)
		}
	}
}
