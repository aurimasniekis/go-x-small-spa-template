package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/conformance"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/linktest"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

func TestTerraLink(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	fixtures := conformance.Fixtures{Resources: map[string]conformance.ResourceFixture{
		"settings": {
			Create: map[string]any{"section": "general", "values": `{"instance_name":"Terraform"}`},
			Update: map[string]any{"section": "general", "values": `{"instance_name":"Terraform", "timezone":"Europe/Vilnius"}`},
		},
		"webhook": {
			Create: map[string]any{"name": "Hook", "url": "https://hooks.example.com/a"},
			Update: map[string]any{"name": "Hook", "url": "https://hooks.example.com/b", "event_types": []any{"user.*"}, "secret_version": 2},
		},
		// example:begin
		"resource": {
			Create: map[string]any{"name": "One"},
			Update: map[string]any{"name": "Two", "description": "Changed", "tags": []any{"a", "b"}, "enabled": false},
		},
		// example:end
	}}
	token := admin.Token("terralink:manage", "settings:read", "settings:manage", "webhooks:read", "webhooks:manage",
		// example:begin
		"resources:read", "resources:write",
		// example:end
	)
	rep := linktest.Conformance(t, s.Handler(), "", s.Link(), fixtures, map[string]string{"Authorization": "Bearer " + token})
	passed := map[string]bool{}
	for _, r := range rep.Results {
		passed[r.Name] = passed[r.Name] || r.Status == conformance.Pass
	}
	for typ := range fixtures.Resources {
		for _, check := range []string{"create returns a conforming state that keeps planned values", "read returns the created instance",
			"update returns a conforming state that keeps planned values", "import by identity returns the instance"} {
			if !passed["resource "+typ+": "+check] {
				t.Errorf("%s: %q did not pass\n%s", typ, check, rep)
			}
		}
	}
	var info httpapi.TerraLinkInfo
	admin.Want(http.StatusOK, "GET", "/api/v1/terralink", nil, &info)
	if len(info.Resources) != len(fixtures.Resources) || info.Endpoint != s.URL {
		t.Errorf("described as %+v", info)
	}
	for _, r := range info.Resources {
		if len(r.Attributes) == 0 || r.Example == "" || r.ImportID == "" {
			t.Errorf("%s is not described: %+v", r.Name, r)
		}
	}

	// Without terralink:manage, or the resource's own permission, nothing runs.
	path := "/terralink/v1/links/" + s.Link().ID() + "/resources/settings/read"
	body := map[string]any{"protocol": "1", "contract": s.Link().Contract(), "prior": map[string]any{"section": "general"}}
	s.Anonymous().Want(http.StatusUnauthorized, "POST", path, body, nil)
	s.WithToken(admin.Token("settings:read", "settings:manage")).Want(http.StatusForbidden, "POST", path, body, nil)
	s.WithToken(admin.Token("terralink:manage")).Want(http.StatusForbidden, "POST", path, body, nil)
}
