package clirequests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestSubmitRateLimited: a key makes at most MaxSubmitsPerWindow requests
// per SubmitWindow, read-only or not, whatever became of them; the next
// one is refused and nothing is created.
func TestSubmitRateLimited(t *testing.T) {
	b := newBench(t)
	for i := range MaxSubmitsPerWindow {
		if _, err := b.submit("show clock"); err != nil {
			t.Fatalf("submit %d: %v", i+1, err)
		}
	}
	if _, err := b.submit("show clock"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("over the limit: %v", err)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM cli_requests WHERE api_key_id = ?`, b.key).Scan(&n)
	if n != MaxSubmitsPerWindow {
		t.Fatalf("%d requests stored", n)
	}
	// Older requests no longer count.
	b.exec(`UPDATE cli_requests SET created_at = ?`, time.Now().Add(-SubmitWindow-time.Minute).Unix())
	if _, err := b.submit("show clock"); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

// TestPendingNotifiedOncePerMinute: requests of one key waiting on one
// site notify it once a minute at most.
func TestPendingNotifiedOncePerMinute(t *testing.T) {
	b := newBench(t)
	for range 3 {
		r := b.mustSubmit("conf t", "hostname x", "end")
		if err := Cancel(context.Background(), b.d, r.ID, b.user); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for {
		select {
		case e := <-b.events:
			if e.Type == evenements.CLIRequestPending {
				n++
			}
			continue
		case <-time.After(300 * time.Millisecond):
		}
		break
	}
	if n != 1 {
		t.Fatalf("%d notifications", n)
	}
}
