package terralink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/protocol"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Settings adds the settings resource, for the given sections. changed runs
// after a section changed, with its name.
func Settings(st *store.Store, sections []settings.Raw, log *slog.Logger, changed func(section string)) func(*link.Link) error {
	h := &settingsHandler{st: st, log: log, changed: changed, sections: map[string]settings.Raw{}}
	for _, s := range sections {
		h.names = append(h.names, s.Name())
		h.sections[s.Name()] = s
	}
	return func(l *link.Link) error { return l.Resource("settings", h.schema(), h) }
}

type settingsHandler struct {
	st       *store.Store
	log      *slog.Logger
	changed  func(string)
	names    []string
	sections map[string]settings.Raw
}

func (h *settingsHandler) schema() schema.Resource {
	list := strings.Join(h.names, ", ")
	secrets := []string{}
	for _, n := range h.names {
		for _, s := range h.sections[n].SecretNames() {
			secrets = append(secrets, "`"+s+"` of `"+n+"`")
		}
	}
	md := "`values` is the section as JSON, written with `jsonencode()`. What it leaves out takes the default, so write only what you change. " +
		"The fields are those of the API's `GET /api/v1/settings/<section>`. Each section exists once: creating one takes it over, and destroying it puts the defaults back, secrets included."
	if len(secrets) > 0 {
		md += "\n\nSecrets go in `secrets_wo` by name, which Terraform does not store: " + strings.Join(secrets, ", ") + ". Raise `secrets_version` to send them again; one left out is removed then."
	}
	return schema.Resource{
		Docs: schema.Docs{
			Summary:       "One section of the settings: " + list + ".",
			Category:      "Settings",
			DescriptionMD: md,
			Examples: []schema.Example{{Title: "Name of the installation", HCL: `resource "` + typeName("settings") + `" "general" {
  section = "general"
  values  = jsonencode({ instance_name = "` + config.Title + ` at home" })
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"section"}, ImportIDDescription: "the section's name, such as general"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"section":         {Type: schema.TypeString, Required: true, ReplaceOnChange: true, Validators: &schema.Validators{OneOf: h.names}, Description: "The section: " + list + "."},
			"values":          {Type: schema.TypeString, Optional: true, Description: "The section as JSON; what it leaves out takes the default."},
			"secrets_wo":      {Type: schema.TypeMap, Element: &schema.TypeSpec{Type: schema.TypeString}, Optional: true, Sensitive: true, WriteOnly: true, Description: "Secrets of the section by name. Never stored by Terraform."},
			"secrets_version": {Type: schema.TypeInt64, Optional: true, Description: "Raise it to send secrets_wo again."},
			"effective":       {Type: schema.TypeString, Computed: true, Description: "The whole section, defaults included, as JSON."},
		},
	}
}

type settingsState struct {
	Section        string  `json:"section"`
	Values         *string `json:"values"`
	SecretsVersion *int64  `json:"secrets_version"`
	Effective      string  `json:"effective"`
}

// applied is the private state: what the server stored at the last create
// or update, so a read can tell drift from the server's own normalizing.
type applied struct {
	Stored string `json:"stored,omitempty"`
}

// stateOf describes a section. values stay as written while the section is
// what they gave; when it changed elsewhere they become the whole section,
// which shows as a difference to put back.
func stateOf(name string, cur any, prior settingsState, private applied) (settingsState, applied) {
	eff := canonical(cur)
	s := settingsState{Section: name, Values: prior.Values, SecretsVersion: prior.SecretsVersion, Effective: eff}
	if private.Stored != "" && private.Stored != eff {
		s.Values = &eff
	}
	return s, applied{Stored: eff}
}

func (h *settingsHandler) put(ctx context.Context, sec settings.Raw, values string, secrets map[string]string) (map[string]any, error) {
	out, err := sec.PutValues(ctx, h.st, []byte(values), secrets)
	if errors.Is(err, settings.ErrSecretInValues) {
		return nil, link.InvalidArgument("/values", "set secrets with secrets_wo", "values are kept in Terraform state; secrets_wo is not.")
	}
	if err != nil {
		err = Fail(ctx, h.log, "change settings", err, nil)
		// The service's field errors concern fields of values.
		var le *link.Error
		if errors.As(err, &le) && le.Code == protocol.CodeInvalidArgument && le.Path == "" {
			return nil, le.AtPath("/values")
		}
		return nil, err
	}
	h.changed(sec.Name())
	return out, nil
}

func (h *settingsHandler) apply(ctx context.Context, cfg settingsState, conf configDecoder, sendSecrets bool) (settingsState, applied, error) {
	ctx, err := Allow(ctx, identity.SettingsManage)
	if err != nil {
		return settingsState{}, applied{}, err
	}
	sec, ok := h.sections[cfg.Section]
	if !ok {
		return settingsState{}, applied{}, link.InvalidArgument("/section", "no such section", "One of "+strings.Join(h.names, ", ")+".")
	}
	var secrets map[string]string
	if sendSecrets {
		var c struct {
			Secrets map[string]string `json:"secrets_wo"`
		}
		if err := conf.Decode(&c); err != nil {
			return settingsState{}, applied{}, err
		}
		secrets = map[string]string{}
		for _, n := range sec.SecretNames() {
			secrets[n] = c.Secrets[n]
			delete(c.Secrets, n)
		}
		for n := range c.Secrets {
			return settingsState{}, applied{}, link.InvalidArgument("/secrets_wo", fmt.Sprintf("the section %s has no secret %s", cfg.Section, n), "")
		}
	}
	cur, err := h.put(ctx, sec, Deref(cfg.Values), secrets)
	if err != nil {
		return settingsState{}, applied{}, err
	}
	s, priv := stateOf(cfg.Section, cur, cfg, applied{})
	return s, priv, nil
}

func (h *settingsHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	var cfg settingsState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	s, priv, err := h.apply(ctx, cfg, req.Config, true)
	if err != nil {
		return nil, err
	}
	return &link.CreateResponse{State: s, Private: priv}, nil
}

func (h *settingsHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := Allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	var prior settingsState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	sec, ok := h.sections[prior.Section]
	if !ok {
		return nil, link.NotFound("no settings section %q", prior.Section)
	}
	if set, err := sec.Stored(ctx, h.st.Read()); err != nil {
		return nil, Fail(ctx, h.log, "read settings", err, nil)
	} else if !set {
		return nil, link.NotFound("the %s settings have their defaults", prior.Section)
	}
	cur, err := sec.GetValues(ctx, h.st)
	if err != nil {
		return nil, Fail(ctx, h.log, "read settings", err, nil)
	}
	var private applied
	_ = json.Unmarshal(req.Private, &private) // absent after an import by an older version
	s, priv := stateOf(prior.Section, cur, prior, private)
	return &link.ReadResponse{State: s, Private: priv}, nil
}

func (h *settingsHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	var cfg, prior settingsState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	s, priv, err := h.apply(ctx, cfg, req.Config, Deref(cfg.SecretsVersion) != Deref(prior.SecretsVersion))
	if err != nil {
		return nil, err
	}
	return &link.UpdateResponse{State: s, Private: priv}, nil
}

// Delete puts the section's defaults back, its secrets removed.
func (h *settingsHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := Allow(ctx, identity.SettingsManage)
	if err != nil {
		return err
	}
	name, _ := req.Prior.String("section")
	sec, ok := h.sections[name]
	if !ok {
		return nil
	}
	if err := sec.Reset(ctx, h.st); err != nil {
		return Fail(ctx, h.log, "reset settings", err, nil)
	}
	h.changed(name)
	return nil
}

func (h *settingsHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := Allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	sec, ok := h.sections[req.ID]
	if !ok {
		return nil, link.NotFound("no settings section %q; import one of %s", req.ID, strings.Join(h.names, ", "))
	}
	cur, err := sec.GetValues(ctx, h.st)
	if err != nil {
		return nil, Fail(ctx, h.log, "import settings", err, nil)
	}
	// A section never set has its defaults and no row; store them, the same
	// values, so the section exists for Terraform from now on.
	set, err := sec.Stored(ctx, h.st.Read())
	if err != nil {
		return nil, Fail(ctx, h.log, "import settings", err, nil)
	}
	if !set {
		ctx, err := Allow(ctx, identity.SettingsManage)
		if err != nil {
			return nil, err
		}
		if cur, err = h.put(ctx, sec, canonical(cur), nil); err != nil {
			return nil, err
		}
	}
	eff := canonical(cur)
	return &link.ImportResponse{State: settingsState{Section: req.ID, Values: &eff, Effective: eff}, Private: applied{Stored: eff}}, nil
}
