package app_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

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
	t.Parallel()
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
	t.Parallel()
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
	if doc := string(get("openapi-3.0.yaml", "application/openapi+yaml")); !strings.Contains(doc, "/auth/me:") {
		t.Error("openapi-3.0.yaml lacks the sign-in API")
	}
	var old any
	if err := json.Unmarshal(get("openapi-3.0.json", "application/openapi+json"), &old); err != nil {
		t.Fatal(err)
	}
	refuse31Types(t, "", old)
}

// refuse31Types walks a 3.0 document, where a type is one name and never null.
// The YAML one is made from the same bytes.
func refuse31Types(t *testing.T, at string, v any) {
	t.Helper()
	switch v := v.(type) {
	case map[string]any:
		if _, list := v["type"].([]any); list || v["type"] == "null" {
			t.Errorf("%s has the 3.1 type %v", at, v["type"])
		}
		for name, child := range v {
			refuse31Types(t, at+"/"+name, child)
		}
	case []any:
		for i, child := range v {
			refuse31Types(t, at+"/"+strconv.Itoa(i), child)
		}
	}
}

// The served document states the token lifetimes the sign-in API is
// configured with, so a client does not expect other ones.
func TestTokenLifetimeInDocument(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	def, most := app.APITokenLifetimes()
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(getDocument(t, s, "openapi.json", "application/openapi+json"), &doc); err != nil {
		t.Fatal(err)
	}
	field := doc.Components.Schemas["AuthIssueTokenRequest"].Properties["expires_in"]
	want := fmt.Sprintf("Left out or 0 means %d. At most %d.", int64(def/time.Second), int64(most/time.Second))
	if !strings.Contains(field.Description, want) {
		t.Errorf("expires_in describes %q, want %q", field.Description, want)
	}
}

// The sign-in API is described as a whole also while a part of it is off.
func TestOpenAPIWithoutAPITokens(t *testing.T) {
	t.Parallel()
	s := apptest.New(t, func(c *config.Config) {
		c.Features.APITokens, c.Features.MCP, c.Features.TerraLink = false, false, false
	})
	// What is off answers as the document says.
	for _, path := range []string{"tokens", "identities"} {
		res := s.Anonymous().Do(t.Context(), http.MethodGet, "/api/v1/auth/"+path, nil, nil)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusNotFound || res.Header.Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
	doc := string(getDocument(t, s, "openapi.yaml", "application/openapi+yaml"))
	for _, id := range signInOperations {
		if !strings.Contains(doc, "operationId: "+id+"\n") {
			t.Errorf("no operation %s", id)
		}
	}
}
