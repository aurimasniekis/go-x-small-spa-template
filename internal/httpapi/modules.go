package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
)

// AuditEvent is an entry of the audit log.
type AuditEvent struct {
	Seq int64 `json:"seq"`
	audit.Event
}

type auditQuery struct {
	humakit.PageParams
	Action     string    `query:"action" doc:"Exact action, such as user.update"`
	ActorID    string    `query:"actor_id"`
	TargetKind string    `query:"target_kind"`
	TargetID   string    `query:"target_id"`
	Outcome    string    `query:"outcome" enum:"success,failure,denied"`
	Since      time.Time `query:"since"`
	Until      time.Time `query:"until"`
}

func badCursor() error { return apperr.New(apperr.CodeInvalid, "the cursor is not valid") }

// AddAudit declares reading and verifying the audit log.
func AddAudit(ops *Operations, log *auditchain.Store) {
	read, tags := Can(identity.AuditRead), []string{"Audit"}
	Add(ops, huma.Operation{OperationID: "list-audit-events", Method: http.MethodGet, Path: "/audit-events", Summary: "List audit events, newest first", Tags: tags}, read,
		func(ctx context.Context, in *auditQuery) (*Body[humakit.Page[AuditEvent]], error) {
			got, err := log.List(ctx, auditchain.ListOptions{
				Action: in.Action, ActorID: in.ActorID, TargetKind: in.TargetKind, TargetID: in.TargetID,
				Outcome: audit.Outcome(in.Outcome), Since: in.Since, Until: in.Until, Limit: in.Size(), Cursor: in.Cursor,
			})
			if errors.Is(err, auditchain.ErrInvalidCursor) {
				return nil, badCursor()
			}
			page := humakit.Page[AuditEvent]{Items: []AuditEvent{}, NextCursor: got.NextCursor}
			for _, r := range got.Records {
				page.Items = append(page.Items, AuditEvent{Seq: r.Seq, Event: r.Event})
			}
			return BodyOf(page, err)
		})
	Add(ops, huma.Operation{OperationID: "verify-audit-log", Method: http.MethodPost, Path: "/audit-events/verify", Summary: "Check the audit log for tampering", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*Body[auditchain.Result], error) {
			return BodyOf(log.Verify(ctx))
		})
}

// AddJobs declares watching and starting background jobs. jobs gives the
// scheduler, which exists only after the operations are declared.
func AddJobs(ops *Operations, jobs func() *scheduler.Scheduler) {
	tags := []string{"Jobs"}
	Add(ops, huma.Operation{OperationID: "list-jobs", Method: http.MethodGet, Path: "/jobs", Summary: "List background jobs", Tags: tags}, Can(identity.JobsRead),
		func(context.Context, *struct{}) (*List[scheduler.Status], error) { return ListOf(jobs().List(), nil) })
	Add(ops, huma.Operation{OperationID: "run-job", Method: http.MethodPost, Path: "/jobs/{name}/run", Summary: "Start a background job now",
		Description: "Answers at once; the job runs in the background. 409 while it is already running.", Tags: tags, DefaultStatus: http.StatusAccepted}, Can(identity.JobsRun),
		func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*Body[scheduler.Status], error) {
			return BodyOf(jobs().Trigger(ctx, in.Name))
		})
}

// CleanupInput says what to clean up.
type CleanupInput struct {
	OlderThanDays int  `json:"older_than_days" minimum:"0" maximum:"36500" doc:"Remove what is older than this many days"`
	DryRun        bool `json:"dry_run" doc:"Only count what would be removed"`
}

// AddStorage declares the storage overview and cleanup.
func AddStorage(ops *Operations, svc *storage.Service) {
	tags := []string{"Storage"}
	Add(ops, huma.Operation{OperationID: "get-storage", Method: http.MethodGet, Path: "/storage", Summary: "What takes up space", Tags: tags}, Can(identity.StorageRead),
		func(ctx context.Context, _ *struct{}) (*Body[storage.Report], error) { return BodyOf(svc.Report(ctx)) })
	Add(ops, huma.Operation{OperationID: "cleanup-storage", Method: http.MethodPost, Path: "/storage/{category}/cleanup", Summary: "Remove old data of a category",
		Description: "This cannot be undone: ask with dry_run first, which only counts.", Tags: tags,
		Extensions: map[string]any{"x-mcp-class": "destructive"}}, Can(identity.StorageManage),
		func(ctx context.Context, in *struct {
			Category string `path:"category"`
			Body     CleanupInput
		}) (*Body[storage.CleanupResult], error) {
			return BodyOf(svc.Cleanup(ctx, in.Category, in.Body.OlderThanDays, in.Body.DryRun))
		})
}

// WebhookWithSecret is a webhook with its signing secret, which only the
// answer that made the secret has.
type WebhookWithSecret struct {
	publish.Webhook
	Secret string `json:"secret" doc:"Signs the deliveries; shown only now"`
}

func withSecret(w publish.Webhook, secret string, err error) (*Versioned[WebhookWithSecret], error) {
	if err != nil {
		return nil, err
	}
	return &Versioned[WebhookWithSecret]{ETag: ETag(w), Body: WebhookWithSecret{Webhook: w, Secret: secret}}, nil
}

type deliveryQuery struct {
	humakit.PageParams
	WebhookID string `query:"webhook_id"`
	Status    string `query:"status" enum:"pending,succeeded,failed,dead"`
}

// AddWebhooks declares webhooks and their deliveries.
func AddWebhooks(ops *Operations, hooks *publish.Webhooks) {
	read, manage, tags := Can(identity.WebhooksRead), Can(identity.WebhooksManage), []string{"Webhooks"}
	Add(ops, huma.Operation{OperationID: "list-event-types", Method: http.MethodGet, Path: "/event-types", Summary: "List the events that are published", Tags: tags}, read,
		func(context.Context, *struct{}) (*List[publish.EventType], error) { return ListOf(hooks.Types(), nil) })
	Add(ops, huma.Operation{OperationID: "list-webhooks", Method: http.MethodGet, Path: "/webhooks", Summary: "List webhooks", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[publish.Webhook], error) { return ListOf(hooks.List(ctx)) })
	Add(ops, huma.Operation{OperationID: "get-webhook", Method: http.MethodGet, Path: "/webhooks/{id}", Summary: "Get a webhook", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[publish.Webhook], error) {
			return VersionedOf(hooks.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "create-webhook", Method: http.MethodPost, Path: "/webhooks", Summary: "Add a webhook",
		Description: "The answer holds the signing secret, which is not shown again.", Tags: tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body publish.WebhookInput }) (*Versioned[WebhookWithSecret], error) {
			return withSecret(hooks.Create(ctx, in.Body))
		})
	Add(ops, huma.Operation{OperationID: "update-webhook", Method: http.MethodPut, Path: "/webhooks/{id}", Summary: "Change a webhook", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body publish.WebhookInput
		}) (*Versioned[publish.Webhook], error) {
			return VersionedOf(hooks.Update(ctx, in.ID, in.Body, Matches[publish.Webhook](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "delete-webhook", Method: http.MethodDelete, Path: "/webhooks/{id}", Summary: "Remove a webhook and its deliveries", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, hooks.Delete(ctx, in.ID) })
	Add(ops, huma.Operation{OperationID: "test-webhook", Method: http.MethodPost, Path: "/webhooks/{id}/test", Summary: "Send a test event now",
		Description: "Answers when the endpoint did, with the delivery. When that takes a few seconds longer than the webhook's timeout, because others are sent first, the answer is the delivery as it waits: pending.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*Body[publish.Delivery], error) {
			return BodyOf(hooks.Test(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "rotate-webhook-secret", Method: http.MethodPost, Path: "/webhooks/{id}/rotate-secret", Summary: "Replace the signing secret",
		Description: "The old secret stops signing at once. The answer holds the new one, which is not shown again.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*Versioned[WebhookWithSecret], error) {
			return withSecret(hooks.RotateSecret(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "list-webhook-deliveries", Method: http.MethodGet, Path: "/webhook-deliveries", Summary: "List deliveries, newest first", Tags: tags}, read,
		func(ctx context.Context, in *deliveryQuery) (*Body[humakit.Page[publish.Delivery]], error) {
			_, id, err := timeCursor(in.PageParams)
			if err != nil {
				return nil, err
			}
			items, err := hooks.Deliveries(ctx, publish.DeliveryQuery{WebhookID: in.WebhookID, Status: in.Status, BeforeID: id, Limit: in.Size() + 1})
			return BodyOf(humakit.Paginate(items, in.Size(), func(d publish.Delivery) (string, string) {
				return strconv.FormatInt(d.CreatedAt.UnixMilli(), 10), d.ID
			}), err)
		})
	Add(ops, huma.Operation{OperationID: "retry-webhook-delivery", Method: http.MethodPost, Path: "/webhook-deliveries/{id}/retry", Summary: "Send a failed delivery again now",
		Description: "It gets all its attempts again. Answers as test-webhook does; the delivery of a disabled webhook waits until that is enabled. 409 for one that is delivered or was not tried yet.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*Body[publish.Delivery], error) {
			return BodyOf(hooks.Retry(ctx, in.ID))
		})
}

// timeCursor reads the cursor of a list ordered by a time in milliseconds.
func timeCursor(p humakit.PageParams) (at int64, id string, err error) {
	key, id, err := p.After()
	if err != nil || key == "" {
		return 0, "", err
	}
	if at, err = strconv.ParseInt(key, 10, 64); err != nil {
		return 0, "", badCursor()
	}
	return at, id, nil
}

// AddPulse declares the state of the connection to Pulse.
func AddPulse(ops *Operations, p *publish.Pulse) {
	tags := []string{"Pulse"}
	Add(ops, huma.Operation{OperationID: "get-pulse-status", Method: http.MethodGet, Path: "/pulse/status", Summary: "Connection to Pulse and waiting events", Tags: tags}, Can(identity.SettingsRead),
		func(ctx context.Context, _ *struct{}) (*Body[publish.PulseStatus], error) {
			return BodyOf(p.Status(ctx))
		})
	Add(ops, huma.Operation{OperationID: "test-pulse", Method: http.MethodPost, Path: "/pulse/test", Summary: "Connect to Pulse again with the stored settings",
		Description: "Publishes nothing.", Tags: tags}, Can(identity.SettingsManage),
		func(ctx context.Context, _ *struct{}) (*Body[publish.PulseStatus], error) { return BodyOf(p.Test(ctx)) })
	Add(ops, huma.Operation{OperationID: "give-up-pulse-event", Method: http.MethodPost, Path: "/pulse/events/{id}/give-up", Summary: "Give up the event that Pulse refuses",
		Description: "Takes only the event that the status names in `refused`; the ones behind it are then sent. " +
			"409 when another event is first in the queue; 503 while this one is first and not refused, such as while Pulse is out of reach. " +
			"An earlier attempt may have reached Pulse, so a given up event may have been delivered.",
		Tags: tags, Extensions: map[string]any{"x-mcp-class": "destructive"}}, Can(identity.SettingsManage),
		func(ctx context.Context, in *ByID) (*Body[publish.PulseStatus], error) {
			return BodyOf(p.GiveUp(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "send-pulse-event-again", Method: http.MethodPost, Path: "/pulse/events/{id}/send-again", Summary: "Queue a given up event again",
		Description: "The ID is in the audit log. The event is normally first in the queue again, " +
			"and holds back the others until it is sent or given up. 404 when no given up event has the ID.",
		Tags: tags}, Can(identity.SettingsManage),
		func(ctx context.Context, in *ByID) (*Body[publish.PulseStatus], error) {
			return BodyOf(p.SendAgain(ctx, in.ID))
		})
}
