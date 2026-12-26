package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
)

// MCPTool is an operation offered to MCP clients.
type MCPTool struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Class       string `json:"class" doc:"read, write or destructive"`
	Permission  string `json:"permission,omitempty" doc:"What the caller's token needs"`
	Enabled     bool   `json:"enabled" doc:"Offered to clients, as far as the MCP settings go"`
}

// MCPCall is a tool call in the activity log.
type MCPCall struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	TokenID    string    `json:"token_id"`
	Tool       string    `json:"tool"`
	Outcome    string    `json:"outcome" doc:"ok, or how the call failed"`
	Status     int       `json:"status" doc:"HTTP status of the API's answer; 0: the API was not called"`
	DurationMS int64     `json:"duration_ms"`
}

// MCPCallQuery selects calls, newest first.
type MCPCallQuery struct {
	Tool, UserID, Outcome string
	BeforeAt              int64
	BeforeID              string
	Limit                 int
}

// MCP is what the MCP server tells the interface.
type MCP interface {
	Tools(ctx context.Context) ([]MCPTool, error)
	Calls(ctx context.Context, q MCPCallQuery) ([]MCPCall, error)
}

type callQuery struct {
	humakit.PageParams
	Tool    string `query:"tool"`
	UserID  string `query:"user_id"`
	Outcome string `query:"outcome"`
}

// AddMCP declares the operations about the MCP server.
func AddMCP(ops *Operations, m MCP) {
	read, tags := Can(identity.MCPRead), []string{"MCP"}
	Add(ops, huma.Operation{OperationID: "list-mcp-tools", Method: http.MethodGet, Path: "/mcp-tools", Summary: "List the tools of the MCP server",
		Description: "The API's own operations. A client sees those its token has the permission for.", Tags: tags, Extensions: excluded()}, read,
		func(ctx context.Context, _ *struct{}) (*List[MCPTool], error) { return ListOf(m.Tools(ctx)) })
	Add(ops, huma.Operation{OperationID: "list-mcp-activity", Method: http.MethodGet, Path: "/mcp-activity", Summary: "List tool calls, newest first",
		Description: "Arguments and results are not kept.", Tags: tags, Extensions: excluded()}, read,
		func(ctx context.Context, in *callQuery) (*Body[humakit.Page[MCPCall]], error) {
			at, id, err := timeCursor(in.PageParams)
			if err != nil {
				return nil, err
			}
			items, err := m.Calls(ctx, MCPCallQuery{Tool: in.Tool, UserID: in.UserID, Outcome: in.Outcome, BeforeAt: at, BeforeID: id, Limit: in.Size() + 1})
			return BodyOf(humakit.Paginate(items, in.Size(), func(c MCPCall) (string, string) {
				return strconv.FormatInt(c.At.UnixMilli(), 10), c.ID
			}), err)
		})
}

// TerraLinkType is a resource or data source Terraform can use.
type TerraLinkType struct {
	Name        string               `json:"name" doc:"Type in Terraform"`
	Summary     string               `json:"summary"`
	Description string               `json:"description,omitempty" doc:"Markdown"`
	Notes       []string             `json:"notes,omitempty" doc:"Markdown"`
	Attributes  []TerraLinkAttribute `json:"attributes"`
	Example     string               `json:"example,omitempty" doc:"Terraform configuration"`
	ImportID    string               `json:"import_id,omitempty" doc:"What the ID of an import is; missing when it cannot be imported"`
}

// TerraLinkAttribute is an attribute of a TerraLinkType. One that is neither
// required nor optional can only be read.
type TerraLinkAttribute struct {
	Name        string   `json:"name" doc:"Attributes of nested objects have their parent's name in front: parent.name"`
	Type        string   `json:"type" doc:"Type in Terraform, such as set(string)"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Optional    bool     `json:"optional,omitempty"`
	Sensitive   bool     `json:"sensitive,omitempty"`
	WriteOnly   bool     `json:"write_only,omitempty" doc:"Never stored by Terraform"`
	Replaces    bool     `json:"replaces,omitempty" doc:"A change makes a new instance"`
	Default     string   `json:"default,omitempty" doc:"As written in Terraform"`
	Values      []string `json:"values,omitempty" doc:"The allowed values"`
	Min         *int64   `json:"min,omitempty"`
	Max         *int64   `json:"max,omitempty"`
	MinLength   *int64   `json:"min_length,omitempty"`
	MaxLength   *int64   `json:"max_length,omitempty"`
}

// TerraLinkInfo is what the server offers to Terraform.
type TerraLinkInfo struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Version     string          `json:"version" doc:"Version of the contract"`
	Endpoint    string          `json:"endpoint" doc:"URL for the provider block"`
	Resources   []TerraLinkType `json:"resources"`
	DataSources []TerraLinkType `json:"data_sources"`
}

// AddTerraLink declares the description of the TerraLink Link. info gives it
// once the Link is built.
func AddTerraLink(ops *Operations, info func() TerraLinkInfo) {
	Add(ops, huma.Operation{OperationID: "get-terralink", Method: http.MethodGet, Path: "/terralink", Summary: "What Terraform can manage here", Tags: []string{"TerraLink"}}, SignedIn(),
		func(context.Context, *struct{}) (*Body[TerraLinkInfo], error) { return BodyOf(info(), nil) })
}
