package terralink

import (
	"reflect"
	"testing"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
)

func TestDescribeAttributes(t *testing.T) {
	text := &schema.TypeSpec{Type: schema.TypeString}
	got := describeAttributes("", map[string]*schema.Attribute{
		"tags":  {Type: schema.TypeSet, Element: text, Optional: true},
		"count": {Type: schema.TypeInt64, Optional: true, Computed: true, Default: int64(3), Validators: &schema.Validators{Min: Ptr(int64(1))}},
		"key":   {Type: schema.TypeString, Optional: true, Sensitive: true, Default: "hidden"},
		"rules": {Type: schema.TypeNested, Nesting: "list", Required: true, Attributes: map[string]*schema.Attribute{
			"labels": {Type: schema.TypeMap, Element: &schema.TypeSpec{Type: schema.TypeList, Element: text}, Computed: true},
		}},
	})
	want := []httpapi.TerraLinkAttribute{
		{Name: "count", Type: "number", Optional: true, Default: "3", Min: Ptr(int64(1))},
		{Name: "key", Type: "string", Optional: true, Sensitive: true},
		{Name: "rules", Type: "list(object)", Required: true},
		{Name: "rules.labels", Type: "map(list(string))"},
		{Name: "tags", Type: "set(string)", Optional: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
