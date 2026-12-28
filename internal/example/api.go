package example

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/terralink"
)

type listInput struct {
	humakit.PageParams
	Q       string `query:"q" maxLength:"200" doc:"Text the name or description contains"`
	Tag     string `query:"tag"`
	Enabled string `query:"enabled" enum:"true,false" doc:"Leave out for both"`
	Sort    string `query:"sort" enum:"name,-name,created_at,-created_at,updated_at,-updated_at" default:"name" doc:"A dash sorts descending"`
}

// operations declares the API. Each operation is also an MCP tool: its
// summary and description are what a model reads.
func (s *Service) operations(ops *httpapi.Operations) {
	read, write, tags := httpapi.Can(Read), httpapi.Can(Write), []string{"Resources"}
	httpapi.Add(ops, huma.Operation{OperationID: "list-resources", Method: http.MethodGet, Path: "/resources", Summary: "List resources", Tags: tags}, read,
		func(ctx context.Context, in *listInput) (*httpapi.Body[humakit.Page[Resource]], error) {
			return httpapi.BodyOf(s.List(ctx, Query{Search: in.Q, Tag: in.Tag, Enabled: in.Enabled, Sort: in.Sort}, in.PageParams))
		})
	httpapi.Add(ops, huma.Operation{OperationID: "get-resource", Method: http.MethodGet, Path: "/resources/{id}", Summary: "Get a resource", Tags: tags}, read,
		func(ctx context.Context, in *httpapi.ByID) (*httpapi.Versioned[Resource], error) {
			return httpapi.VersionedOf(s.Get(ctx, in.ID))
		})
	httpapi.Add(ops, huma.Operation{OperationID: "create-resource", Method: http.MethodPost, Path: "/resources", Summary: "Create a resource", Tags: tags,
		DefaultStatus: http.StatusCreated}, write,
		func(ctx context.Context, in *struct{ Body Input }) (*httpapi.Versioned[Resource], error) {
			return httpapi.VersionedOf(s.Create(ctx, in.Body))
		})
	httpapi.Add(ops, huma.Operation{OperationID: "update-resource", Method: http.MethodPut, Path: "/resources/{id}", Summary: "Replace a resource", Tags: tags}, write,
		func(ctx context.Context, in *struct {
			httpapi.ByID
			humakit.IfMatchInput
			Body Input
		}) (*httpapi.Versioned[Resource], error) {
			return httpapi.VersionedOf(s.Update(ctx, in.ID, in.Body, httpapi.Matches[Resource](in.IfMatchInput)))
		})
	httpapi.Add(ops, huma.Operation{OperationID: "delete-resource", Method: http.MethodDelete, Path: "/resources/{id}", Summary: "Delete a resource", Tags: tags}, write,
		func(ctx context.Context, in *httpapi.ByID) (*struct{}, error) { return nil, s.Delete(ctx, in.ID) })
}

func (s *Service) terralink(log *slog.Logger) func(*link.Link) error {
	return func(l *link.Link) error { return l.Resource("resource", definition(), &handler{s: s, log: log}) }
}

func definition() schema.Resource {
	text := schema.TypeString
	return schema.Resource{
		Docs: schema.Docs{Summary: "A resource of the example module.", Category: "Example",
			DescriptionMD: "The token needs `terralink:manage` and `resources:write`.",
			Examples: []schema.Example{{HCL: `resource "tl_` + config.Ident() + `_resource" "printer" {
  name        = "Printer"
  description = "Second floor"
  tags        = ["office"]
}`}}},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the resource's ID"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":          {Type: text, Computed: true, Stable: true, Description: "The resource's ID."},
			"name":        {Type: text, Required: true, Validators: &schema.Validators{MinLength: terralink.Ptr(int64(1)), MaxLength: terralink.Ptr(int64(100)), Pattern: `^\S(.*\S)?$`}, Description: "A unique name."},
			"description": {Type: text, Optional: true, Computed: true, Default: "", Description: "What it is."},
			"tags":        {Type: schema.TypeSet, Element: &schema.TypeSpec{Type: text}, Optional: true, Description: "Lower-case letters, digits and dashes."},
			"enabled":     {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "Whether it is in use."},
		},
	}
}

type state struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Enabled     bool     `json:"enabled"`
}

func stateOf(r Resource, prior state) state {
	return state{ID: r.ID, Name: r.Name, Description: r.Description, Tags: terralink.OptionalList(r.Tags, prior.Tags), Enabled: r.Enabled}
}

func (c state) input() Input {
	return Input{Name: c.Name, Description: c.Description, Tags: c.Tags, Enabled: c.Enabled}
}

type handler struct {
	s   *Service
	log *slog.Logger
}

func (h *handler) fail(ctx context.Context, what string, err error) error {
	return terralink.Fail(ctx, h.log, what, err, definition().Attributes)
}

func (h *handler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := terralink.Allow(ctx, Write)
	if err != nil {
		return nil, err
	}
	var cfg state
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	r, err := h.s.Create(ctx, cfg.input())
	if err != nil {
		return nil, h.fail(ctx, "create a resource", err)
	}
	return &link.CreateResponse{State: stateOf(r, cfg)}, nil
}

func (h *handler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := terralink.Allow(ctx, Read)
	if err != nil {
		return nil, err
	}
	var prior state
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	r, err := h.s.Get(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read a resource", err)
	}
	return &link.ReadResponse{State: stateOf(r, prior)}, nil
}

func (h *handler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := terralink.Allow(ctx, Write)
	if err != nil {
		return nil, err
	}
	var cfg, prior state
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	in := cfg.input()
	// Terraform does not manage the review time, so it must not remove it.
	in.keepReview = true
	r, err := h.s.Update(ctx, prior.ID, in, nil)
	if err != nil {
		return nil, h.fail(ctx, "change a resource", err)
	}
	return &link.UpdateResponse{State: stateOf(r, cfg)}, nil
}

func (h *handler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := terralink.Allow(ctx, Write)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "delete a resource", h.s.Delete(ctx, id))
}

func (h *handler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := terralink.Allow(ctx, Read)
	if err != nil {
		return nil, err
	}
	r, err := h.s.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a resource", err)
	}
	return &link.ImportResponse{State: stateOf(r, state{})}, nil
}
