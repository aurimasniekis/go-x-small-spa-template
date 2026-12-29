package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

const deadURL = "http://127.0.0.1:9/hook"

// adminNamed creates an administrator and signs them in.
func adminNamed(s *apptest.Server, admin *apptest.Client, name string) (identity.User, *apptest.Client) {
	var u identity.User
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(name, "admin"), &u)
	return u, s.SignIn(name, apptest.AdminPassword)
}

func named(t *testing.T, admin *apptest.Client, name string, more map[string]any) publish.Webhook {
	t.Helper()
	in := map[string]any{"name": name}
	for k, v := range more {
		in[k] = v
	}
	return webhookTo(t, admin, deadURL, in)
}

func hookNow(t *testing.T, admin *apptest.Client, id string) (w publish.Webhook) {
	t.Helper()
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks/"+id, nil, &w)
	return w
}

// state checks whether a webhook is on and why the server turned it off.
func state(t *testing.T, admin *apptest.Client, w publish.Webhook, enabled bool, reason string) {
	t.Helper()
	if got := hookNow(t, admin, w.ID); got.Enabled != enabled || got.DisabledReason != reason {
		t.Errorf("%s: enabled %v, reason %q; want %v, %q", got.Name, got.Enabled, got.DisabledReason, enabled, reason)
	}
}

// setAccount replaces an account as the users page does.
func setAccount(admin *apptest.Client, u identity.User, more map[string]any) {
	in := map[string]any{"username": u.Username, "roles": []string{"admin"}}
	for k, v := range more {
		in[k] = v
	}
	admin.Put(http.StatusOK, "/api/v1/users/"+u.ID, in, nil)
}

// put changes a webhook, keeping its name.
func put(admin *apptest.Client, w publish.Webhook, enabled bool) {
	admin.Put(http.StatusOK, "/api/v1/webhooks/"+w.ID,
		map[string]any{"name": w.Name, "url": w.URL, "enabled": enabled, "event_types": w.EventTypes}, nil)
}

func disableEntries(t *testing.T, admin *apptest.Client) []auditEvent {
	t.Helper()
	var log list[auditEvent]
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=webhook.disable&limit=100", nil, &log)
	return log.Items
}

func TestWebhooksFollowTheirAccount(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	_, asCarol := adminNamed(s, admin, "carol")

	mine := named(t, asBob, "Bob's", nil)
	off := named(t, asBob, "Bob's, off", map[string]any{"enabled": false})
	others := named(t, admin, "Admin's", nil)
	if mine.CreatedBy == nil || *mine.CreatedBy != (publish.Creator{ID: bob.ID, Name: "bob"}) {
		t.Fatalf("created by %+v", mine.CreatedBy)
	}
	byToken := named(t, s.WithToken(asBob.Token("webhooks:manage", "webhooks:read", "settings:manage", "settings:read")), "By token", nil)
	if byToken.CreatedBy == nil || byToken.CreatedBy.ID != bob.ID {
		t.Fatalf("with a token: created by %+v", byToken.CreatedBy)
	}
	// Whoever changes a webhook does not become its creator.
	put(asCarol, mine, true)
	put(asBob, others, true)

	setAccount(admin, bob, map[string]any{"disabled": true})
	state(t, admin, mine, false, "account_disabled")
	state(t, admin, byToken, false, "account_disabled")
	state(t, admin, off, false, "")
	state(t, admin, others, true, "")
	entries := disableEntries(t, admin)
	if len(entries) != 2 {
		t.Fatalf("entries: %+v", entries)
	}
	for _, e := range entries {
		if e.Details["reason"] != "account_disabled" || e.Details["account_id"] != bob.ID || e.Actor.Name != apptest.AdminName || e.Outcome != "success" {
			t.Errorf("entry: %+v", e)
		}
	}
	// The event about the account itself no longer goes to its webhooks.
	for _, d := range deliveries(admin, "webhook_id="+mine.ID) {
		if d.EventType == "user.updated" {
			t.Errorf("queued after the account was disabled: %+v", d)
		}
	}

	// A person turns one on again, which clears the reason, and enabling the
	// account leaves it on.
	put(admin, byToken, true)
	setAccount(admin, bob, map[string]any{"disabled": false})
	state(t, admin, byToken, true, "")
	state(t, admin, mine, false, "account_disabled")
	put(admin, mine, true)
	state(t, admin, mine, true, "")

	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/users/"+bob.ID, nil, nil)
	state(t, admin, mine, false, "account_deleted")
	state(t, admin, byToken, false, "account_deleted")
	state(t, admin, off, false, "")
	state(t, admin, others, true, "")
	if by := hookNow(t, admin, mine.ID).CreatedBy; by == nil || by.Name != "bob" {
		t.Errorf("after the account was deleted: created by %+v", by)
	}
	// Two when disabled, two when deleted.
	if n := len(disableEntries(t, admin)); n != 4 {
		t.Errorf("%d entries, want 4", n)
	}
}

func TestWebhooksStayWhenAccountKeepsAccess(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	mine := named(t, asBob, "Bob's", nil)
	unknown := named(t, asBob, "Unknown", nil)
	exec(t, s, "UPDATE webhooks SET created_by = '', created_by_name = '' WHERE name = 'Unknown'")

	setAccount(admin, bob, map[string]any{"password": "another long password"})
	setAccount(admin, bob, map[string]any{"roles": []string{"viewer"}})
	admin.Want(http.StatusNoContent, "POST", "/api/v1/users/"+bob.ID+"/reset-two-factor", nil, nil)
	state(t, admin, mine, true, "")

	setAccount(admin, bob, map[string]any{"disabled": true})
	state(t, admin, mine, false, "account_disabled")
	state(t, admin, unknown, true, "")
	if by := hookNow(t, admin, unknown.ID).CreatedBy; by != nil {
		t.Errorf("created by %+v, want unknown", by)
	}
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/users/"+bob.ID, nil, nil)
	state(t, admin, unknown, true, "")
}

func TestLaterChangesOfADisabledAccountsWebhook(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	mine := named(t, asBob, "Bob's", nil)

	setAccount(admin, bob, map[string]any{"disabled": true})
	// A form opened before must not save over the change.
	if got := hookNow(t, admin, mine.ID); got.Version <= mine.Version {
		t.Errorf("version %d, was %d", got.Version, mine.Version)
	}
	put(admin, mine, false)
	state(t, admin, mine, false, "account_disabled")
	// Saving the disabled account again is not another end of its access.
	put(admin, mine, true)
	setAccount(admin, bob, map[string]any{"disabled": true})
	state(t, admin, mine, true, "")
}

func TestWebhooksFollowTheirAccountWhileModuleIsOff(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	mine := named(t, asBob, "Bob's", nil)

	s.Reconfigure(func(c *config.Config) { c.Features.Webhooks = false })
	setAccount(s.Admin(), bob, map[string]any{"disabled": true})
	s.Reconfigure(func(c *config.Config) { c.Features.Webhooks = true })
	state(t, s.Admin(), mine, false, "account_disabled")
}

func TestOnlyAUserIsAWebhooksCreator(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	named(t, s.Admin(), "Admin's", nil) // lets the server send to deadURL
	h, _, err := s.Webhooks.Create(store.System(t.Context(), "test"), publish.WebhookInput{Name: "The server's", URL: deadURL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if by := hookNow(t, s.Admin(), h.ID).CreatedBy; by != nil {
		t.Errorf("created by %+v, want unknown", by)
	}
}

func TestAccountStaysWhenWebhookEntryFails(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	mine := named(t, asBob, "Bob's", nil)
	exec(t, s, "CREATE TRIGGER no_entry BEFORE INSERT ON audit_events WHEN new.action = 'webhook.disable' BEGIN SELECT RAISE(ABORT, 'no entry'); END")

	admin.Put(http.StatusInternalServerError, "/api/v1/users/"+bob.ID, map[string]any{"username": "bob", "roles": []string{"admin"}, "disabled": true}, nil)
	admin.Want(http.StatusInternalServerError, "DELETE", "/api/v1/users/"+bob.ID, nil, nil)

	var u identity.User
	admin.Want(http.StatusOK, "GET", "/api/v1/users/"+bob.ID, nil, &u)
	if u.Disabled {
		t.Error("the account was disabled")
	}
	asBob.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, nil)
	state(t, admin, mine, true, "")
	if got := hookNow(t, admin, mine.ID); got.Version != mine.Version {
		t.Errorf("version %d, was %d", got.Version, mine.Version)
	}
}

// A database from before webhooks kept their creator gets it from the audit
// log, as far as that still has the entry.
func TestWebhookCreatorsFromAuditLog(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	bob, asBob := adminNamed(s, admin, "bob")
	known := named(t, asBob, "Known", nil)
	lost := named(t, asBob, "Lost", nil)
	bySystem := named(t, asBob, "By the system", nil)
	refused := named(t, asBob, "Refused", nil)
	exec(t, s, "UPDATE audit_events SET actor_kind = 'system' WHERE action = 'webhook.create' AND target_name = 'By the system'")
	exec(t, s, "UPDATE audit_events SET outcome = 'denied' WHERE action = 'webhook.create' AND target_name = 'Refused'")
	exec(t, s, "DELETE FROM audit_events WHERE action = 'webhook.create' AND target_name = 'Lost'")
	for _, column := range []string{"created_by", "created_by_name", "disabled_reason"} {
		exec(t, s, "ALTER TABLE webhooks DROP COLUMN "+column)
	}
	// The migration after it changed the accounts: give these their old form too.
	exec(t, s, `
ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1));
UPDATE users SET disabled = disabled_at <> 0;
ALTER TABLE users DROP COLUMN disabled_at;
ALTER TABLE users DROP COLUMN email;
ALTER TABLE users DROP COLUMN email_verified_at;
ALTER TABLE users DROP COLUMN version;
DROP INDEX user_roles_role;
DROP TABLE auth_group_members;
DROP TABLE auth_group_roles;
DROP TABLE auth_groups;
DROP TABLE user_recovery_codes;
CREATE TABLE user_recovery_codes (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    digest  BLOB NOT NULL,
    used_at INTEGER NOT NULL DEFAULT 0
) STRICT;
DELETE FROM schema_migrations WHERE version >= 4`)
	s.Restart()
	admin = s.Admin()

	if by := hookNow(t, admin, known.ID).CreatedBy; by == nil || *by != (publish.Creator{ID: bob.ID, Name: "bob"}) {
		t.Errorf("known: created by %+v", by)
	}
	if by := hookNow(t, admin, lost.ID).CreatedBy; by != nil {
		t.Errorf("lost: created by %+v", by)
	}
	for _, w := range []publish.Webhook{bySystem, refused} {
		if by := hookNow(t, admin, w.ID).CreatedBy; by != nil {
			t.Errorf("%s: created by %+v, want unknown", w.Name, by)
		}
	}
	state(t, admin, known, true, "")
	setAccount(admin, bob, map[string]any{"disabled": true})
	state(t, admin, known, false, "account_disabled")
	state(t, admin, lost, true, "")
}
