package app_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/aurimasniekis/go-x/buildinfo"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

func TestOpenAPIIsCurrent(t *testing.T) {
	s := apptest.NewWith(t, func(o *app.Options) { o.Info = buildinfo.Info{Version: "dev"} })
	want, err := s.API.OpenAPI().YAML()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("api/openapi.yaml differs from what the server serves; run make gen")
	}
}
