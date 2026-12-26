package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// AddSettings declares reading and replacing one section of settings. changed,
// which may be nil, runs after a change.
func AddSettings[T any](ops *Operations, st *store.Store, section *settings.Section[T], changed func()) {
	tags, path := []string{"Settings"}, "/settings/"+section.Name()
	var secrets string
	if names := section.SecretNames(); len(names) > 0 {
		secrets = "Secrets (" + strings.Join(names, ", ") + ") are never returned: has_<name> says one is stored. Leave one out to keep it, or send clear_<name> to remove it."
	}
	Add(ops, huma.Operation{OperationID: "get-settings-" + section.Name(), Method: http.MethodGet, Path: path, Summary: section.Title() + " settings",
		Description: secrets, Tags: tags}, Can(identity.SettingsRead),
		func(ctx context.Context, _ *struct{}) (*Versioned[T], error) {
			return VersionedOf(section.Get(ctx, st.Read()))
		})
	Add(ops, huma.Operation{OperationID: "update-settings-" + section.Name(), Method: http.MethodPut, Path: path, Summary: "Change the " + strings.ToLower(section.Title()[:1]) + section.Title()[1:] + " settings",
		Description: secrets, Tags: tags}, Can(identity.SettingsManage),
		func(ctx context.Context, in *struct {
			humakit.IfMatchInput
			Body T
		}) (*Versioned[T], error) {
			v, err := section.Put(ctx, st, in.Body, Matches[T](in.IfMatchInput))
			if err == nil && changed != nil {
				changed()
			}
			return VersionedOf(v, err)
		})
}
