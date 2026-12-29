package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"
)

// A user's own API token is created or revoked only while the session that
// asks for it is live and the account enabled: that is asked in the
// transaction that writes.
func TestTokenChangeNeedsSessionAtWrite(t *testing.T) {
	t.Parallel()
	const path = "/api/v1/auth/tokens"
	create := map[string]any{"name": "late", "permissions": []map[string]string{{"object": "*", "action": "*"}}}
	for _, e := range endings() {
		if e.token || e.status != http.StatusUnauthorized {
			continue // a role is no matter of the session; a token's scope is capped at every use
		}
		for _, action := range []string{"token.issue", "token.revoke"} {
			t.Run(action+"/"+e.name, func(t *testing.T) {
				t.Parallel()
				c := newCaller(t, false)
				kept := issue(t, c.client, "*", "*")
				send, target := request(c, "POST", path, create, nil), ""
				if action == "token.revoke" {
					send, target = request(c, "DELETE", path+"/"+kept.ID, nil, nil), kept.ID
				}

				got := endBeforeWrite(t, c.s, send,
					func(tx *sqlitedb.Tx) error { return e.end(t.Context(), c, tx) }, func(*sqlitedb.Tx) {})

				if got != (answered{http.StatusUnauthorized, "unauthenticated"}) {
					t.Errorf("answered %+v", got)
				}
				var all, live int
				if err := c.s.Store.Read().QueryRowContext(t.Context(), "SELECT count(*), count(*) FILTER (WHERE revoked_at = 0) FROM auth_api_tokens").Scan(&all, &live); err != nil {
					t.Fatal(err)
				}
				if all != 1 || live != 1 {
					t.Errorf("%d tokens stored, %d of them live, want the one from before", all, live)
				}
				if ev := lastEvent(t, c.admin, action); ev.Outcome != "failure" || ev.Reason != "account_changed" || ev.Actor.Name != "carol" || ev.Target.ID != target {
					t.Errorf("recorded %+v", ev)
				}
			})
		}
	}
}

// While the session holds, both are stored, also while others write.
func TestTokenChangeOfLiveSession(t *testing.T) {
	t.Parallel()
	const path = "/api/v1/auth/tokens"
	c := newCaller(t, false)
	nothing := func(*sqlitedb.Tx) error { return nil }
	create := map[string]any{"name": "late", "permissions": []map[string]string{{"object": "*", "action": "*"}}}
	if got := endBeforeWrite(t, c.s, request(c, "POST", path, create, nil), nothing, func(*sqlitedb.Tx) {}); got.status != http.StatusCreated {
		t.Errorf("create answered %+v", got)
	}
	issued := issue(t, c.client, "*", "*")
	if got := endBeforeWrite(t, c.s, request(c, "DELETE", path+"/"+issued.ID, nil, nil), nothing, func(*sqlitedb.Tx) {}); got.status != http.StatusNoContent {
		t.Errorf("revoke answered %+v", got)
	}
	c.s.WithToken(issued.Token).Want(http.StatusUnauthorized, "GET", myPreferences, nil, nil)
	c.client.Want(http.StatusNotFound, "DELETE", path+"/tok_unknown", nil, nil)
}
