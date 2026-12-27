package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/yaml"
)

// Document is the published OpenAPI document: what is registered with the API,
// and the sign-in API, which go-x serves and describes. The sign-in API is added
// to a copy and never registered, so it is no tool of the MCP server.
type Document struct {
	JSON, YAML     []byte // OpenAPI 3.1
	JSON30, YAML30 []byte // the same as 3.0, for older tools
}

// NewDocument adds signIn, go-x's document of the sign-in API, to api's. A path,
// schema or security scheme that both have and that differs is an error, and so
// is an operation ID used twice.
func NewDocument(api huma.API, signIn []byte) (*Document, error) {
	src := api.OpenAPI()
	own, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	merged, err := merge(own, signIn)
	if err != nil {
		return nil, fmt.Errorf("add the sign-in API to the OpenAPI document: %w", err)
	}
	d := &Document{}
	if d.JSON, err = json.Marshal(merged); err != nil {
		return nil, err
	}
	// huma converts only its own type to 3.0: the merged members go along as
	// extensions, which win over its fields. It needs Components to be set.
	rest := map[string]any{}
	for _, m := range merged {
		if m.name != "openapi" && m.name != "info" {
			rest[m.name] = m.value
		}
	}
	old := &huma.OpenAPI{OpenAPI: src.OpenAPI, Info: src.Info, Components: src.Components, Extensions: rest}
	if d.JSON30, err = old.Downgrade(); err != nil {
		return nil, err
	}
	if d.JSON30, err = nullable30(d.JSON30); err != nil {
		return nil, err
	}
	if d.YAML, err = toYAML(d.JSON); err != nil {
		return nil, err
	}
	d.YAML30, err = toYAML(d.JSON30)
	return d, err
}

// Mount serves the document below Prefix, where huma would serve its own.
func (d *Document) Mount(mux *http.ServeMux) {
	for name, body := range map[string][]byte{
		"openapi.json": d.JSON, "openapi.yaml": d.YAML,
		"openapi-3.0.json": d.JSON30, "openapi-3.0.yaml": d.YAML30,
	} {
		kind := "application/openapi+" + name[strings.LastIndexByte(name, '.')+1:]
		mux.HandleFunc("GET "+Prefix+"/"+name, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(body)
		})
	}
}

func toYAML(doc []byte) ([]byte, error) {
	var out bytes.Buffer
	err := yaml.Convert(&out, bytes.NewReader(doc))
	return out.Bytes(), err
}

// nullable30 rewrites what huma's Downgrade leaves as it is: go-x writes "this
// or null" as anyOf with the type null, which 3.0 does not have.
func nullable30(doc []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		return nil, err
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			of, _ := v["anyOf"].([]any)
			if len(of) == 2 && v["allOf"] == nil && reflect.DeepEqual(of[1], map[string]any{"type": "null"}) {
				delete(v, "anyOf")
				v["allOf"], v["nullable"] = of[:1], true
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(v)
	return json.Marshal(v)
}

// merge adds the paths, schemas and security schemes of go-x's document to own.
func merge(own, signIn []byte) (object, error) {
	var doc, components object
	var add struct {
		Paths      map[string]json.RawMessage            `json:"paths"`
		Components map[string]map[string]json.RawMessage `json:"components"`
	}
	if err := json.Unmarshal(own, &doc); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(signIn, &add); err != nil {
		return nil, err
	}
	paths := map[string]json.RawMessage{}
	for path, item := range add.Paths {
		// go-x writes whole paths; ours are relative to the server's URL.
		rel, ok := strings.CutPrefix(path, Prefix)
		if !ok {
			return nil, fmt.Errorf("the path %s is not below %s", path, Prefix)
		}
		var err error
		if paths[rel], err = addNotFound(item); err != nil {
			return nil, err
		}
	}
	if err := doc.add("paths", paths); err != nil {
		return nil, err
	}
	if err := uniqueOperationIDs(doc.get("paths")); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(doc.get("components"), &components); err != nil {
		return nil, err
	}
	for _, kind := range slices.Sorted(maps.Keys(add.Components)) {
		if kind != "schemas" && kind != "securitySchemes" {
			return nil, fmt.Errorf("components.%s would be left out", kind)
		}
		if err := components.add(kind, add.Components[kind]); err != nil {
			return nil, err
		}
	}
	return doc, doc.set("components", components)
}

// addNotFound lists the 404 of the operations that go-x does not mount while
// API tokens are off or single sign-on is not configured. go-x describes only
// what is mounted, so it lists no 404 for them.
func addNotFound(item json.RawMessage) (json.RawMessage, error) {
	var ops map[string]any
	if err := json.Unmarshal(item, &ops); err != nil {
		return nil, err
	}
	for _, v := range ops {
		op, _ := v.(map[string]any)
		switch op["operationId"] {
		case "authIssueToken", "authListTokens", "authListIdentities":
			responses, ok := op["responses"].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s has no responses", op["operationId"])
			}
			responses["404"] = map[string]any{
				"description": "Problem code: not_found",
				"content": map[string]any{"application/problem+json": map[string]any{
					"schema": map[string]any{"$ref": "#/components/schemas/AuthProblem"},
				}},
			}
		}
	}
	return json.Marshal(ops)
}

// uniqueOperationIDs refuses an operation ID used twice: the document would be
// invalid, and clients generated from it would not build.
func uniqueOperationIDs(paths json.RawMessage) error {
	var items map[string]map[string]any
	if err := json.Unmarshal(paths, &items); err != nil {
		return err
	}
	seen := map[string]string{}
	for _, path := range slices.Sorted(maps.Keys(items)) {
		for _, method := range slices.Sorted(maps.Keys(items[path])) {
			op, _ := items[path][method].(map[string]any)
			id, _ := op["operationId"].(string)
			if id == "" {
				continue
			}
			here := strings.ToUpper(method) + " " + path
			if first, ok := seen[id]; ok {
				return fmt.Errorf("the operation ID %q is used twice: %s and %s", id, first, here)
			}
			seen[id] = here
		}
	}
	return nil
}

// object is a JSON object that keeps the order of its members, so that the
// merged document reads like the one huma writes.
type object []member

type member struct {
	name  string
	value json.RawMessage
}

// UnmarshalJSON reads the members in order.
func (o *object) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("not a JSON object: %v", err)
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string) // a member's name is always one
		m := member{name: name}
		if err := dec.Decode(&m.value); err != nil {
			return err
		}
		*o = append(*o, m)
	}
	return nil
}

// MarshalJSON writes the members in order.
func (o object) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, m := range o {
		name, err := json.Marshal(m.name)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = append(append(append(out, name...), ':'), m.value...)
	}
	return append(out, '}'), nil
}

func (o object) index(name string) int {
	return slices.IndexFunc(o, func(m member) bool { return m.name == name })
}

// get returns the member's value, an empty object when there is none.
func (o object) get(name string) json.RawMessage {
	if i := o.index(name); i >= 0 {
		return o[i].value
	}
	return json.RawMessage("{}")
}

func (o *object) set(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if i := o.index(name); i >= 0 {
		(*o)[i].value = b
	} else {
		*o = append(*o, member{name, b})
	}
	return nil
}

// add adds members to the object in name, sorted by name as huma writes them.
func (o *object) add(name string, members map[string]json.RawMessage) error {
	var into object
	if err := json.Unmarshal(o.get(name), &into); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(members)) {
		if into.index(key) < 0 {
			into = append(into, member{key, members[key]})
			continue
		}
		var a, b any
		if err := json.Unmarshal(into.get(key), &a); err != nil {
			return err
		}
		if err := json.Unmarshal(members[key], &b); err != nil {
			return err
		}
		if !reflect.DeepEqual(a, b) {
			return fmt.Errorf("%s: %q is defined twice, differently", name, key)
		}
	}
	slices.SortFunc(into, func(a, b member) int { return strings.Compare(a.name, b.name) })
	return o.set(name, into)
}
