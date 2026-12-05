package sauvegardes

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// pas est l'intervalle des contrôles du planificateur : c'est la
// planification réglée qui décide, pas ce pas, pour qu'un changement de
// réglage prenne effet sans redémarrage.
var pas = time.Minute

// reessai est l'attente après un échec avant de retenter : un échec n'est
// pas notifié à chaque minute.
const reessai = time.Hour

// planificateur porte l'état des sauvegardes planifiées.
type planificateur struct {
	d       *app.Deps
	echecLe time.Time
}

// Demarrer lance les sauvegardes planifiées, jusqu'à la fin de ctx.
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

// verifier sauvegarde si l'échéance qui suit la dernière archive est
// passée, ou s'il n'y a aucune archive. La dernière échéance traitée se
// lit dans les archives, jamais depuis le démarrage : un hub redémarré
// souvent sauvegarde quand même, et un hub arrêté pendant plusieurs
// échéances ne sauvegarde qu'une fois en revenant (l'archive faite, la
// prochaine échéance est dans le futur).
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
	// Un échec est journalisé et notifié par Creer.
	if _, err := Creer(ctx, p.d, Systeme); err != nil && !errors.Is(err, ErrEnCours) {
		p.echecLe = maintenant
		return
	}
	p.echecLe = time.Time{}
}
