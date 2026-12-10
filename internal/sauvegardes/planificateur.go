package sauvegardes

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// pas is the interval of the scheduler's checks: the configured schedule
// decides, not this step, so that a setting change takes effect without a
// restart.
var pas = time.Minute

// reessai is the wait after a failure before retrying: a failure is not
// notified every minute.
const reessai = time.Hour

// planificateur carries the state of the scheduled backups.
type planificateur struct {
	d       *app.Deps
	echecLe time.Time
}

// Demarrer runs the scheduled backups, until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	p := &planificateur{d: d}
	go func() {
		t := time.NewTicker(pas)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case maintenant := <-t.C:
				p.verifier(ctx, maintenant)
			}
		}
	}()
}

// verifier backs up if the deadline following the last archive has
// passed, or if there is no archive. The last handled deadline is read
// from the archives, never since startup: a hub restarted often still
// backs up, and a hub stopped during several deadlines only backs up once
// on coming back (the archive made, the next deadline is in the future).
func (p *planificateur) verifier(ctx context.Context, maintenant time.Time) {
	r, err := LireReglages(ctx, p.d)
	if err != nil {
		log.Printf("sauvegardes: réglages : %v", err)
		return
	}
	if r.Planif.Rythme == RythmeJamais {
		return
	}
	if !p.echecLe.IsZero() && maintenant.Sub(p.echecLe) < reessai {
		return
	}
	l, err := Lister(p.d.Cfg.Sauvegardes)
	if err == nil && len(l) > 0 {
		echeance, ok := r.Planif.Prochaine(l[0].CreeLe, reglages.Fuseau(ctx, p.d))
		if !ok || maintenant.Before(echeance) {
			return
		}
	}
	// A failure is logged and notified by Creer.
	if _, err := Creer(ctx, p.d, Systeme); err != nil && !errors.Is(err, ErrEnCours) {
		p.echecLe = maintenant
		return
	}
	p.echecLe = time.Time{}
}
