package journal

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Refused attempts (wrong password, unknown token, pairing code…) come
// from outside, as fast as anyone sends them: their lines are bounded so
// that a flood of requests does not fill the database.
const (
	// echecsFenetre: one line per action and source per window.
	echecsFenetre = time.Minute
	// echecsMax lines per window, all sources together.
	echecsMax = 60
	// suiviesMax bounds the memory of the sources seen.
	suiviesMax = 10000
)

// echecs is the hub's bound.
var echecs = nouvelleBorne(echecsFenetre, echecsMax)

// ActionNonEcrits is the action of the line that tells, when a window
// opens, how many failures the ceiling of the window before dropped: the
// detail is "<total> (<action> <count>, …)". A flood of failures saturates
// the ceiling but does not go unseen.
const ActionNonEcrits = "journal.failures_not_logged"

// EcrireEchec writes, as Ecrire, the line of a refused attempt from
// source (the counting key of the client's address, app.CleLimite, or of
// a box): at most one line per action and source per minute, and 60 per
// minute in all, the surplus being summed up by one line (ActionNonEcrits)
// once the minute is over. false: the line was not written.
func EcrireEchec(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail, source string) (bool, error) {
	return echecs.ecrire(ctx, db, acteurID, acteur, boitierID, action, detail, source, time.Now())
}

// OublierEchecs empties the bound (tests that count refused attempts).
func OublierEchecs() {
	echecs.mu.Lock()
	defer echecs.mu.Unlock()
	echecs.vus, echecs.debut, echecs.n, echecs.omis = map[string]time.Time{}, time.Time{}, 0, map[string]int{}
}

// borne counts the lines written per action and source, and in all, over
// fixed windows.
type borne struct {
	mu      sync.Mutex
	fenetre time.Duration
	max     int
	vus     map[string]time.Time // action and source → line written at
	debut   time.Time            // start of the current window (ceiling)
	n       int                  // lines of the current window
	omis    map[string]int       // action → lines dropped by the ceiling
}

func nouvelleBorne(fenetre time.Duration, max int) *borne {
	return &borne{fenetre: fenetre, max: max, vus: map[string]time.Time{}, omis: map[string]int{}}
}

func (b *borne) ecrire(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail, source string, quand time.Time) (bool, error) {
	ok, resume := b.permettre(action, source, quand)
	if resume != "" {
		if err := Ecrire(ctx, db, nil, "", nil, ActionNonEcrits, resume); err != nil {
			return false, err
		}
	}
	if !ok {
		return false, nil
	}
	return true, Ecrire(ctx, db, acteurID, acteur, boitierID, action, detail)
}

// permettre counts a line of action from source at quand; false beyond
// the bound. resume, when not empty, is the detail of the ActionNonEcrits
// line of the window that has just ended.
func (b *borne) permettre(action, source string, quand time.Time) (ok bool, resume string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	limite := quand.Add(-b.fenetre)
	if quand.Sub(b.debut) >= b.fenetre {
		b.debut, b.n = quand, 0
		resume = b.resumer()
	}
	cle := action + "\x00" + source
	if t, ok := b.vus[cle]; ok && t.After(limite) {
		return false, resume
	}
	if b.n >= b.max {
		b.omis[action]++
		return false, resume
	}
	if len(b.vus) >= suiviesMax {
		for k, t := range b.vus {
			if !t.After(limite) {
				delete(b.vus, k)
			}
		}
		if len(b.vus) >= suiviesMax {
			b.omis[action]++
			return false, resume
		}
	}
	b.vus[cle] = quand
	b.n++
	return true, resume
}

// resumer returns the detail of the ActionNonEcrits line for the lines
// dropped so far, "" if none, and forgets them.
func (b *borne) resumer() string {
	if len(b.omis) == 0 {
		return ""
	}
	actions := make([]string, 0, len(b.omis))
	total := 0
	for a, n := range b.omis {
		actions = append(actions, a)
		total += n
	}
	slices.Sort(actions)
	parts := make([]string, len(actions))
	for i, a := range actions {
		parts[i] = fmt.Sprintf("%s %d", a, b.omis[a])
	}
	clear(b.omis)
	return fmt.Sprintf("%d (%s)", total, strings.Join(parts, ", "))
}
