package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// sseEvent is one event of a change stream.
type sseEvent struct{ name, data string }

// sseReader reads the events of a change stream one at a time. The stream
// ends with the test.
type sseReader struct {
	t  *testing.T
	sc *bufio.Scanner
}

func openChanges(t *testing.T, c *apptest.Client, query string) *sseReader {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	res := c.Do(ctx, "GET", "/api/v1/changes?"+query, nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("change stream: %s", res.Status)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return &sseReader{t: t, sc: bufio.NewScanner(res.Body)}
}

// next returns the next event and skips comments.
func (r *sseReader) next() sseEvent {
	r.t.Helper()
	var e sseEvent
	for r.sc.Scan() {
		line := r.sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			e.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			e.data = strings.TrimPrefix(line, "data: ")
		case line == "" && e.name != "":
			return e
		}
	}
	r.t.Fatalf("the stream ended: %v", r.sc.Err())
	return e
}

// TestChangeStreamWithin checks that live=1&within=S sends the changes of the
// last S seconds before the live ones, and that a stream without within does not.
func TestChangeStreamWithin(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var vera user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), &vera)

	// Opened right after the change, the stream replays it.
	r := openChanges(t, admin, "live=1&within=60")
	first := r.next()
	var pos struct{ Within, Latest int64 }
	if err := json.Unmarshal([]byte(first.data), &pos); err != nil || first.name != "position" || pos.Within != 60 {
		t.Fatalf("first event %+v (%v), want a position with within", first, err)
	}
	e := r.next()
	for e.name != "change" || !strings.Contains(e.data, vera.ID) {
		e = r.next()
	}
	var replayed struct{ Seq int64 }
	if err := json.Unmarshal([]byte(e.data), &replayed); err != nil || replayed.Seq > pos.Latest {
		t.Fatalf("replayed change %+v (%v), want a number up to latest %d", e, err, pos.Latest)
	}

	// Without within the position has none, and the change made before it is not sent.
	plain := openChanges(t, admin, "live=1")
	if e := plain.next(); e.name != "position" || strings.Contains(e.data, "within") || strings.Contains(e.data, "latest") {
		t.Fatalf("first event %+v, want a position without within and latest", e)
	}
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	if e := plain.next(); e.name != "change" || !strings.Contains(e.data, bob.ID) {
		t.Fatalf("got %+v, want the change of bob only", e)
	}
}
