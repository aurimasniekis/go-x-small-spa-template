package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/webhook"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// verifies reports whether a delivery's signature is right for the secret.
func verifies(secret, header string, body []byte, now time.Time, tolerance time.Duration) bool {
	return webhook.Verify([]byte(secret), header, body, now, tolerance) == nil
}

// sendDue sends what is due, once, and stops when nothing is left to send. A
// test that uses it does not call Server.Work.
func sendDue(t *testing.T, s *apptest.Server) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Webhooks.Run(ctx)
	}()
	defer func() {
		stop()
		<-done
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var left int
		// go-x takes a time more than its longest pause ahead for a clock error.
		if err := s.Store.Read().QueryRowContext(t.Context(), `SELECT count(*) FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id
			WHERE d.state = 'sending' OR d.state = 'pending' AND e.disabled_at = 0 AND (d.next_at <= ?1 OR d.next_at > ?1 + 21660000)`,
			time.Now().UnixMilli()).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d deliveries were not sent", left)
		}
	}
}

// makeDue ends the pauses before the next attempts.
func makeDue(t *testing.T, s *apptest.Server) {
	t.Helper()
	exec(t, s, `UPDATE webhook_deliveries SET next_at = 1 WHERE state = 'pending'`)
}
