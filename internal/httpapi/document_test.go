package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

func TestDocumentNameConflicts(t *testing.T) {
	cfg := huma.DefaultConfig("Test", "1")
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{"session": {Type: "http", Scheme: "bearer"}}
	api := humago.New(http.NewServeMux(), cfg)
	api.OpenAPI().Components.Schemas.Map()["Name"] = &huma.Schema{Type: "string"}
	api.OpenAPI().AddOperation(&huma.Operation{OperationID: "own", Method: http.MethodGet, Path: "/own", Responses: map[string]*huma.Response{
		"200": {Description: "OK", Content: map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Ref: "#/components/schemas/Name"}}}},
	}})

	for name, c := range map[string]struct{ signIn, wantErr string }{
		"other names":   {`{"paths":{"/api/v1/auth/me":{"get":{}}},"components":{"schemas":{"AuthMe":{"type":"string"}}}}`, ""},
		"same content":  {`{"components":{"schemas":{"Name":{"type":"string"}}}}`, ""},
		"schema":        {`{"components":{"schemas":{"Name":{"type":"integer"}}}}`, `schemas: "Name" is defined twice`},
		"path":          {`{"paths":{"/api/v1/own":{"post":{}}}}`, `paths: "/own" is defined twice`},
		"scheme":        {`{"components":{"securitySchemes":{"session":{"type":"apiKey"}}}}`, `securitySchemes: "session" is defined twice`},
		"operation ID":  {`{"paths":{"/api/v1/zz":{"get":{"operationId":"own"}}}}`, `the operation ID "own" is used twice: GET /own and GET /zz`},
		"outside":       {`{"paths":{"/elsewhere":{}}}`, "not below"},
		"other section": {`{"components":{"responses":{}}}`, "would be left out"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := httpapi.NewDocument(api, []byte(c.signIn))
			switch {
			case c.wantErr == "" && err != nil:
				t.Error(err)
			case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
				t.Errorf("error %v, want %q", err, c.wantErr)
			}
		})
	}
}
