package example_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/example"
)

type page struct {
	Items []example.Resource `json:"items"`
	Next  string             `json:"next_cursor"`
}

const path = "/api/v1/resources"

func names(p page) []string {
	out := []string{}
	for _, r := range p.Items {
		out = append(out, r.Name)
	}
	return out
}

func TestCRUD(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	for name, role := range map[string]string{"vera": "viewer", "ed": "editor"} {
		admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": name, "roles": []string{role}, "password": apptest.AdminPassword}, nil)
	}
	viewer, editor := s.SignIn("vera", apptest.AdminPassword), s.SignIn("ed", apptest.AdminPassword)

	in := map[string]any{"name": " Printer ", "tags": []string{"office", "b", "office"}, "enabled": true}
	viewer.Want(http.StatusForbidden, "POST", path, in, nil)
	var r example.Resource
	etag := editor.Want(http.StatusCreated, "POST", path, in, &r).Get("ETag")
	if r.Name != "Printer" || !slices.Equal(r.Tags, []string{"b", "office"}) || r.Version != 1 || etag == "" {
		t.Fatalf("created %+v, etag %q", r, etag)
	}
	editor.Want(http.StatusConflict, "POST", path, map[string]any{"name": "PRINTER", "enabled": true}, nil)
	var p struct {
		Errors []struct{ Field string }
	}
	editor.Want(http.StatusUnprocessableEntity, "POST", path, map[string]any{"name": "x", "tags": []string{"Not Valid"}, "enabled": true}, &p)
	if len(p.Errors) != 1 || p.Errors[0].Field != "tags" {
		t.Errorf("a bad tag: %+v", p)
	}

	one := path + "/" + r.ID
	viewer.Want(http.StatusOK, "GET", one, nil, nil)
	change := map[string]any{"name": "Scanner", "description": "Second floor", "enabled": false}
	viewer.Want(http.StatusForbidden, "PUT", one, change, nil, http.Header{"If-Match": {etag}})
	editor.Want(http.StatusOK, "PUT", one, change, &r, http.Header{"If-Match": {etag}})
	if r.Name != "Scanner" || r.Enabled || len(r.Tags) != 0 || r.Version != 2 {
		t.Errorf("updated %+v", r)
	}
	editor.Want(http.StatusPreconditionFailed, "PUT", one, change, nil, http.Header{"If-Match": {etag}})
	editor.Want(http.StatusNoContent, "DELETE", one, nil, nil)
	editor.Want(http.StatusNotFound, "GET", one, nil, nil)
	editor.Want(http.StatusNotFound, "DELETE", one, nil, nil)

	var log struct {
		Items []struct {
			Action string
			Actor  struct{ Name string }
		}
	}
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?target_kind=resource", nil, &log)
	var actions []string
	for _, e := range log.Items {
		actions = append(actions, e.Action+" "+e.Actor.Name)
	}
	if want := []string{"resource.delete ed", "resource.update ed", "resource.create ed"}; !slices.Equal(actions, want) {
		t.Errorf("audit: %v", actions)
	}
}

func TestList(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	for i, name := range []string{"delta", "Alpha", "charlie", "bravo", "100%"} {
		tags := []string{"all"}
		if i%2 == 0 {
			tags = append(tags, "even")
		}
		admin.Want(http.StatusCreated, "POST", path, map[string]any{"name": name, "description": fmt.Sprintf("number %d", i), "tags": tags, "enabled": i != 0}, nil)
	}
	get := func(query string) (p page) {
		t.Helper()
		admin.Want(http.StatusOK, "GET", path+"?"+query, nil, &p)
		return p
	}
	for query, want := range map[string][]string{
		"":                          {"100%", "Alpha", "bravo", "charlie", "delta"},
		"sort=-name":                {"delta", "charlie", "bravo", "Alpha", "100%"},
		"q=ALPHA":                   {"Alpha"},
		"q=" + url.QueryEscape("%"): {"100%"},
		"q=number+3":                {"bravo"},
		"tag=even":                  {"100%", "charlie", "delta"},
		"enabled=false":             {"delta"},
		"enabled=true&tag=even":     {"100%", "charlie"},
	} {
		if got := names(get(query)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	// Pages in every order cover every resource once, even when times tie.
	for _, sort := range []string{"name", "-name", "created_at", "-created_at", "updated_at", "-updated_at"} {
		var got []string
		for cursor := ""; ; {
			p := get("limit=2&sort=" + sort + "&cursor=" + url.QueryEscape(cursor))
			got = append(got, names(p)...)
			if cursor = p.Next; cursor == "" {
				break
			}
		}
		if want := names(get("sort=" + sort)); !slices.Equal(got, want) || len(got) != 5 {
			t.Errorf("pages by %s: %v, want %v", sort, got, want)
		}
	}
	first := get("limit=1&sort=name")
	admin.Want(http.StatusUnprocessableEntity, "GET", path+"?sort=created_at&cursor="+url.QueryEscape(first.Next), nil, nil)
	admin.Want(http.StatusUnprocessableEntity, "GET", path+"?cursor=nonsense", nil, nil)
	admin.Want(http.StatusUnprocessableEntity, "GET", path+"?sort=secret", nil, nil)
}

func TestDisabled(t *testing.T) {
	s := apptest.New(t, func(c *config.Config) { c.Features.Example = false })
	admin := s.Admin()
	admin.Want(http.StatusNotFound, "GET", path, nil, nil)
	res := admin.Do(t.Context(), "GET", "/api/v1/event-types", nil, nil)
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var types struct{ Items []struct{ Name string } }
	if err := json.Unmarshal(b, &types); err != nil {
		t.Fatal(err)
	}
	for _, e := range types.Items {
		if e.Name == "resource.created" {
			t.Error("a disabled module still lists its events")
		}
	}
	// Its data stays for when it is on again.
	s.Reconfigure(func(c *config.Config) { c.Features.Example = true })
	s.Admin().Want(http.StatusOK, "GET", path, nil, nil)
}

// The review time is an instant: stored and answered in UTC, absent when there
// is none.
func TestReviewAt(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	want := time.Date(2030, 3, 15, 4, 0, 0, 0, time.UTC)

	var r example.Resource
	etag := admin.Want(http.StatusCreated, "POST", path, map[string]any{"name": "Printer", "enabled": true, "review_at": "2030-03-15T09:30:00+05:30"}, &r).Get("ETag")
	one := path + "/" + r.ID
	raw := map[string]any{}
	admin.Want(http.StatusOK, "GET", one, nil, &raw)
	if raw["review_at"] != "2030-03-15T04:00:00Z" || !r.ReviewAt.Equal(want) {
		t.Fatalf("created with %v", raw["review_at"])
	}

	// Terraform has no field for it, so its change leaves it.
	link := "/terralink/v1/links/" + s.Link().ID() + "/resources/resource/update"
	state := map[string]any{"id": r.ID, "name": "Printer", "description": "", "enabled": true}
	planned := map[string]any{"id": r.ID, "name": "Scanner", "description": "", "enabled": true}
	s.WithToken(admin.Token("terralink:manage", "resources:read", "resources:write")).Want(http.StatusOK, "POST", link,
		map[string]any{"protocol": "1", "contract": s.Link().Contract(), "prior": state, "planned": planned}, nil)
	etag = admin.Want(http.StatusOK, "GET", one, nil, &r).Get("ETag")
	if r.Name != "Scanner" || !r.ReviewAt.Equal(want) {
		t.Fatalf("after Terraform: %q, %v", r.Name, r.ReviewAt)
	}

	admin.Want(http.StatusUnprocessableEntity, "PUT", one, map[string]any{"name": "Scanner", "enabled": true, "review_at": "9999-12-31T23:00:00-05:00"}, nil, http.Header{"If-Match": {etag}})
	admin.Want(http.StatusUnprocessableEntity, "PUT", one, map[string]any{"name": "Scanner", "enabled": true, "review_at": "2030-03-15T09:30"}, nil, http.Header{"If-Match": {etag}})

	// A replacement without it removes it, as it does every optional field.
	admin.Want(http.StatusOK, "PUT", one, map[string]any{"name": "Scanner", "enabled": true}, nil, http.Header{"If-Match": {etag}})
	raw = map[string]any{}
	admin.Want(http.StatusOK, "GET", one, nil, &raw)
	if v, there := raw["review_at"]; there {
		t.Errorf("left out, still %v", v)
	}
}

func TestIfMatch(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var r example.Resource
	admin.Want(http.StatusCreated, "POST", path, map[string]any{"name": "Printer", "enabled": true}, &r)
	apptest.CheckIfMatch(t, admin, path+"/"+r.ID, func(n int) any {
		return map[string]any{"name": fmt.Sprint("Scanner ", n), "enabled": false}
	})
}
