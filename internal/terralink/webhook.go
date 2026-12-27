package terralink

import (
	"context"
	"log/slog"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// Webhooks adds the webhook resource.
func Webhooks(hooks *publish.Webhooks, log *slog.Logger) func(*link.Link) error {
	return func(l *link.Link) error {
		return l.Resource("webhook", webhookSchema(), &webhookHandler{hooks: hooks, log: log})
	}
}

func webhookSchema() schema.Resource {
	rotated := &schema.KeepPrior{UnlessChanged: []string{"secret_version"}}
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "A webhook: an HTTP endpoint events are posted to, signed with a secret.",
			Category: "Events",
			DescriptionMD: "Failed deliveries are tried again. A destination on a private network must be allowed in the `webhooks` " +
				"settings section first.",
			Examples: []schema.Example{{Title: "User changes", HCL: `resource "` + typeName("webhook") + `" "automation" {
  name        = "Automation"
  url         = "https://hooks.example.com/events"
  event_types = ["user.*"]
}`}},
			Notes: []schema.Note{{Kind: "warning", MD: "The webhook's `secret` is kept in Terraform state, which is how Terraform can hand it to the receiver. Raise `secret_version` to replace it."}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the webhook's ID"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":      {Type: schema.TypeString, Computed: true, Stable: true, Description: "The webhook's ID."},
			"name":    {Type: schema.TypeString, Required: true, Validators: &schema.Validators{MinLength: Ptr(int64(1)), MaxLength: Ptr(int64(100)), Pattern: `^\S(.*\S)?$`}, Description: "A unique name for people."},
			"url":     {Type: schema.TypeString, Required: true, Validators: &schema.Validators{MaxLength: Ptr(int64(2000))}, Description: "The http(s) address deliveries are posted to."},
			"enabled": {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "A disabled webhook receives nothing."},
			"event_types": {Type: schema.TypeSet, Element: &schema.TypeSpec{Type: schema.TypeString}, Optional: true,
				Description: "Event names such as user.created, prefixes such as user.*, or * for all; unset: all."},
			"timeout_seconds": {Type: schema.TypeInt64, Optional: true, Computed: true, Default: int64(10), Validators: &schema.Validators{Min: Ptr(int64(1)), Max: Ptr(int64(60))}, Description: "Seconds to wait for the endpoint."},
			"max_attempts":    {Type: schema.TypeInt64, Optional: true, Computed: true, Default: int64(8), Validators: &schema.Validators{Min: Ptr(int64(1)), Max: Ptr(int64(20))}, Description: "Attempts before a delivery is given up."},
			"secret":          {Type: schema.TypeString, Computed: true, Sensitive: true, KeepPrior: rotated, Description: "The signing secret. Null after an import."},
			"secret_version":  {Type: schema.TypeInt64, Optional: true, Description: "Raise it to replace the secret."},
			"secret_hint":     {Type: schema.TypeString, Computed: true, KeepPrior: rotated, Description: "The secret's last characters."},
		},
	}
}

type webhookState struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	URL            string   `json:"url"`
	Enabled        bool     `json:"enabled"`
	EventTypes     []string `json:"event_types"`
	TimeoutSeconds int64    `json:"timeout_seconds"`
	MaxAttempts    int64    `json:"max_attempts"`
	Secret         *string  `json:"secret"`
	SecretVersion  *int64   `json:"secret_version"`
	SecretHint     string   `json:"secret_hint"`
}

func webhookOf(w publish.Webhook, prior webhookState, secret *string) webhookState {
	return webhookState{ID: w.ID, Name: w.Name, URL: w.URL, Enabled: w.Enabled, EventTypes: OptionalList(w.EventTypes, prior.EventTypes),
		TimeoutSeconds: int64(w.TimeoutSeconds), MaxAttempts: int64(w.MaxAttempts), Secret: secret, SecretVersion: prior.SecretVersion, SecretHint: w.SecretHint}
}

func webhookInput(c webhookState) publish.WebhookInput {
	return publish.WebhookInput{Name: c.Name, URL: c.URL, Enabled: c.Enabled, EventTypes: c.EventTypes,
		TimeoutSeconds: int(c.TimeoutSeconds), MaxAttempts: int(c.MaxAttempts)}
}

type webhookHandler struct {
	hooks *publish.Webhooks
	log   *slog.Logger
}

func (h *webhookHandler) fail(ctx context.Context, what string, err error) error {
	return Fail(ctx, h.log, what, err, webhookSchema().Attributes)
}

func (h *webhookHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := Allow(ctx, identity.WebhooksManage)
	if err != nil {
		return nil, err
	}
	var cfg webhookState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	w, secret, err := h.hooks.Create(ctx, webhookInput(cfg))
	if err != nil {
		return nil, h.fail(ctx, "create a webhook", err)
	}
	return &link.CreateResponse{State: webhookOf(w, cfg, &secret)}, nil
}

func (h *webhookHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := Allow(ctx, identity.WebhooksRead)
	if err != nil {
		return nil, err
	}
	var prior webhookState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	w, err := h.hooks.Get(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read a webhook", err)
	}
	return &link.ReadResponse{State: webhookOf(w, prior, prior.Secret)}, nil
}

func (h *webhookHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := Allow(ctx, identity.WebhooksManage)
	if err != nil {
		return nil, err
	}
	var cfg, prior webhookState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	w, err := h.hooks.Update(ctx, prior.ID, webhookInput(cfg), nil)
	if err != nil {
		return nil, h.fail(ctx, "change a webhook", err)
	}
	secret := prior.Secret
	if Deref(cfg.SecretVersion) != Deref(prior.SecretVersion) {
		rotated, s, err := h.hooks.RotateSecret(ctx, w.ID)
		if err != nil {
			return nil, h.fail(ctx, "replace a webhook's secret", err)
		}
		w, secret = rotated, &s
	}
	return &link.UpdateResponse{State: webhookOf(w, cfg, secret)}, nil
}

func (h *webhookHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := Allow(ctx, identity.WebhooksManage)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove a webhook", h.hooks.Delete(ctx, id))
}

func (h *webhookHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := Allow(ctx, identity.WebhooksRead)
	if err != nil {
		return nil, err
	}
	w, err := h.hooks.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a webhook", err)
	}
	return &link.ImportResponse{State: webhookOf(w, webhookState{}, nil)}, nil
}
