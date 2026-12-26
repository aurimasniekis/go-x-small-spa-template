package main

import (
	"cmp"
	"context"
	"errors"
)

// people are the accounts; the first is the administrator the server starts
// with.
//
//nolint:gochecknoglobals // read-only table
var people = []struct {
	username, name, role, about string
	disabled                    bool
}{
	{username: "admin", role: "admin", about: "may do everything"},
	{username: "mara", name: "Mara Lind", role: "editor", about: "may change content, not the server"},
	{username: "tomas", name: "Tomas Berg", role: "viewer", about: "may only look"},
	{username: "oskar", name: "Oskar Wren", role: "viewer", disabled: true},
}

// fill enters the demo data. Add what your product is about here, so that
// "make demo" shows it with something in it.
func fill(ctx context.Context, url, origin, hooks string) error {
	s := site{url: url, origin: origin}
	admin := s.signIn(ctx, people[0].username)

	admin.put("/settings/general", object{"instance_name": "Demo", "timezone": ""})
	admin.put("/settings/webhooks", object{"allow_http": true, "allowed_networks": []string{"127.0.0.0/8"}})
	// Before the other data, so that its events are delivered.
	admin.post("/webhooks", object{"name": "Automation", "url": hooks + "/works", "enabled": true, "event_types": []string{}}, nil)
	admin.post("/webhooks", object{"name": "Old chat bridge", "url": hooks + "/broken", "enabled": true, "event_types": []string{"user.*"}, "max_attempts": 3}, nil)

	for _, p := range people[1:] {
		admin.post("/users", object{"username": p.username, "display_name": p.name, "roles": []string{p.role}, "disabled": p.disabled, "password": demoPassword}, nil)
	}
	if admin.err != nil {
		return admin.err // the others could not sign in
	}
	mara, tomas := s.signIn(ctx, "mara"), s.signIn(ctx, "tomas")
	// example:begin
	fillResources(mara)
	// example:end

	admin.token("Terraform", 365, "*:*")
	admin.token("Status display", 30, "system:read")
	assistant := admin.token("Assistant", 90, "users:manage", "audit:read")
	admin.post("/jobs/housekeeping/run", nil, nil)
	if err := cmp.Or(admin.err, mara.err, tomas.err); err != nil {
		return err
	}
	return errors.Join(
		s.assistant(ctx, assistant, toolCall{"list_users", object{}}, toolCall{"list_audit_events", object{"limit": 5}}, toolCall{"get_user", object{"id": "nobody"}}),
	)
}
