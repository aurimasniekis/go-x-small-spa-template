package terralink

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

func describeType(id string, docs schema.Docs, attributes map[string]*schema.Attribute) httpapi.TerraLinkType {
	t := httpapi.TerraLinkType{Name: typeName(id), Summary: docs.Summary, Description: docs.DescriptionMD, Attributes: describeAttributes("", attributes)}
	for _, n := range docs.Notes {
		t.Notes = append(t.Notes, n.MD)
	}
	if len(docs.Examples) > 0 {
		t.Example = docs.Examples[0].HCL
	}
	return t
}

// describeAttributes lists attributes by name, each followed by those nested in it.
func describeAttributes(prefix string, attributes map[string]*schema.Attribute) []httpapi.TerraLinkAttribute {
	out := []httpapi.TerraLinkAttribute{}
	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		a := attributes[name]
		d := httpapi.TerraLinkAttribute{Name: prefix + name, Type: attributeType(a), Description: a.Description,
			Required: a.Required, Optional: a.Optional, Sensitive: a.Sensitive, WriteOnly: a.WriteOnly, Replaces: a.ReplaceOnChange}
		// A default of a secret would be one.
		if a.Default != nil && !a.Sensitive {
			if b, err := json.Marshal(a.Default); err == nil {
				d.Default = string(b)
			}
		}
		if v := a.Validators; v != nil {
			d.Values, d.Min, d.Max, d.MinLength, d.MaxLength = v.OneOf, v.Min, v.Max, v.MinLength, v.MaxLength
		}
		out = append(out, d)
		out = append(out, describeAttributes(prefix+name+".", a.Attributes)...)
	}
	return out
}

func attributeType(a *schema.Attribute) string {
	if a.Type != schema.TypeNested {
		return typeString(&schema.TypeSpec{Type: a.Type, Element: a.Element, Fields: a.Fields})
	}
	if a.Nesting == "" || a.Nesting == "single" {
		return "object"
	}
	return a.Nesting + "(object)"
}

// typeString writes a type as Terraform does.
func typeString(t *schema.TypeSpec) string {
	switch {
	case t == nil:
		return "any"
	case t.Element != nil:
		return t.Type + "(" + typeString(t.Element) + ")"
	case t.Type == schema.TypeInt64:
		return "number"
	}
	return t.Type
}
