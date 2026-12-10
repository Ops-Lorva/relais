package clirequests

// Limits on how often a key submits and how often its pending requests
// notify a site: an AI looping on run_commands must neither flood the
// approvers nor the table.

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

const (
	// MaxSubmitsPerWindow requests per key per SubmitWindow, whatever
	// their class and what became of them.
	MaxSubmitsPerWindow = 30
	SubmitWindow        = 10 * time.Minute
	// pendingNotifyEvery: a key's pending requests notify a site once per
	// this period at most.
	pendingNotifyEvery = time.Minute
)

// rateLimited says whether key made MaxSubmitsPerWindow requests or more
// in the last SubmitWindow.
func rateLimited(ctx context.Context, d *app.Deps, key int64) (bool, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cli_requests WHERE api_key_id = ? AND created_at > ?`,
		key, time.Now().Add(-SubmitWindow).Unix()).Scan(&n)
	return n >= MaxSubmitsPerWindow, err
}

// notified holds, per hub, when each key last notified each site.
var notified sync.Map // *app.Deps → *notifyState

type notifyState struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// notifyPending publishes cli.request_pending for request r of u, unless
// the same key already notified the same site within pendingNotifyEvery.
func notifyPending(d *app.Deps, u *app.Utilisateur, r *Request, equipment string) {
	v, _ := notified.LoadOrStore(d, &notifyState{last: map[string]time.Time{}})
	st := v.(*notifyState)
	k := strconv.FormatInt(r.APIKeyID, 10) + "/" + strconv.FormatInt(r.SiteID, 10)
	now := time.Now()
	st.mu.Lock()
	if t, ok := st.last[k]; ok && now.Sub(t) < pendingNotifyEvery {
		st.mu.Unlock()
		return
	}
	st.last[k] = now
	st.mu.Unlock()
	box := r.BoxID
	d.Evenements.Publier(evenements.Evenement{Type: evenements.CLIRequestPending, Quand: now, BoitierID: &box,
		ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"request": r.ID, "equipment": equipment}})
}
