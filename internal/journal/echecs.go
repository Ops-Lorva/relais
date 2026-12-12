package journal

import (
	"context"
	"database/sql"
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

// EcrireEchec writes, as Ecrire, the line of a refused attempt from
// source (the counting key of the client's address, app.CleLimite, or of
// a box): at most one line per action and source per minute, and 60 per
// minute in all. false: the line was not written.
func EcrireEchec(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail, source string) (bool, error) {
	return echecs.ecrire(ctx, db, acteurID, acteur, boitierID, action, detail, source, time.Now())
}

// OublierEchecs empties the bound (tests that count refused attempts).
func OublierEchecs() {
	echecs.mu.Lock()
	defer echecs.mu.Unlock()
	echecs.vus, echecs.debut, echecs.n = map[string]time.Time{}, time.Time{}, 0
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
}

func nouvelleBorne(fenetre time.Duration, max int) *borne {
	return &borne{fenetre: fenetre, max: max, vus: map[string]time.Time{}}
}

func (b *borne) ecrire(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail, source string, quand time.Time) (bool, error) {
	if !b.permettre(action, source, quand) {
		return false, nil
	}
	return true, Ecrire(ctx, db, acteurID, acteur, boitierID, action, detail)
}

// permettre counts a line of action from source at quand; false beyond
// the bound.
func (b *borne) permettre(action, source string, quand time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	limite := quand.Add(-b.fenetre)
	if quand.Sub(b.debut) >= b.fenetre {
		b.debut, b.n = quand, 0
	}
	cle := action + "\x00" + source
	if t, ok := b.vus[cle]; ok && t.After(limite) {
		return false
	}
	if b.n >= b.max {
		return false
	}
	if len(b.vus) >= suiviesMax {
		for k, t := range b.vus {
			if !t.After(limite) {
				delete(b.vus, k)
			}
		}
		if len(b.vus) >= suiviesMax {
			return false
		}
	}
	b.vus[cle] = quand
	b.n++
	return true
}
