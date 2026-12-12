package techniciens

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// refusDeSuite is the number of refusals in a row for the same identifier
// on a box that publishes boitier.pin_refuse.
const refusDeSuite = 3

// refusParBoitier bounds the runs of refusals kept for a box: the
// identifiers are typed on the box, a box sending made-up ones must not
// grow the table without bound.
const refusParBoitier = 64

// Event budget of a box: at most budgetEvenements events of each type
// per budgetFenetre are published. The surplus is counted and told, as
// held_back, by the first event published after the window; the journal
// keeps every message.
const (
	budgetEvenements = 5
	budgetFenetre    = 10 * time.Minute
)

// budgetCle identifies a budget: a box and an event type.
type budgetCle struct {
	boitierID int64
	typ       evenements.Type
}

// budget counts the events of a window opened at debut: n published,
// retenus held back.
type budget struct {
	debut      time.Time
	n, retenus int
}

// publier publishes e for box boitierID within the box's budget for its
// type.
func (s *service) publier(boitierID int64, e evenements.Evenement) {
	now := s.maintenant()
	cle := budgetCle{boitierID, e.Type}
	s.mu.Lock()
	b := s.budgets[cle]
	if b == nil || now.Sub(b.debut) >= budgetFenetre {
		retenus := 0
		if b != nil {
			retenus = b.retenus
		}
		b = &budget{debut: now, retenus: retenus}
		s.budgets[cle] = b
	}
	if b.n >= budgetEvenements {
		b.retenus++
		premier := b.retenus == 1
		s.mu.Unlock()
		if premier {
			log.Printf("techniciens: box %d: %s events held back until %s", boitierID, e.Type, b.debut.Add(budgetFenetre).Format(time.RFC3339))
		}
		return
	}
	b.n++
	retenus := b.retenus
	b.retenus = 0
	s.mu.Unlock()
	if retenus > 0 {
		e.Detail["held_back"] = strconv.Itoa(retenus)
	}
	s.d.Evenements.Publier(e)
}

// recevoir handles a technician message from the box: entry, exit or
// refusal of technician mode.
func (s *service) recevoir(boitierID int64, m agentproto.Message) {
	var mt agentproto.ModeTechnicien
	if err := m.Lire(&mt); err != nil {
		log.Printf("techniciens: boîtier %d : technicien illisible : %v", boitierID, err)
		return
	}
	ctx := context.Background()
	var err error
	switch mt.Action {
	case "entree", "sortie":
		err = s.modeTechnicien(ctx, boitierID, mt)
	case "refus":
		err = s.refuser(ctx, boitierID, mt)
	default:
		err = fmt.Errorf("action %q inconnue", mt.Action)
	}
	if err != nil {
		log.Printf("techniciens: boîtier %d : %v", boitierID, err)
	}
}

// modeTechnicien logs an entry or an exit under the user's name in the
// database, if they appear in the box's current list.
func (s *service) modeTechnicien(ctx context.Context, boitierID int64, mt agentproto.ModeTechnicien) error {
	liste, err := Liste(ctx, s.d, boitierID)
	if err != nil {
		return err
	}
	var nom string
	connu := false
	for _, t := range liste {
		if t.UtilisateurID == mt.UtilisateurID && strings.EqualFold(t.Identifiant, mt.Identifiant) {
			nom, connu = t.Nom, true
			break
		}
	}
	detail := detailAnnonce(mt, reglages.Fuseau(ctx, s.d))
	if !connu {
		boitier, err := nomBoitier(ctx, s.d.DB, boitierID)
		if err != nil {
			return err
		}
		return journal.Ecrire(ctx, s.d.DB, nil, boitier, &boitierID, "journal.technician_unknown",
			fmt.Sprintf("%d %s · %s", mt.UtilisateurID, mt.Identifiant, detail))
	}

	s.mu.Lock()
	delete(s.refus[boitierID], strings.ToLower(mt.Identifiant))
	s.mu.Unlock()

	action := "journal.technician_mode_on"
	if mt.Action == "sortie" {
		action = "journal.technician_mode_off"
	}
	id := mt.UtilisateurID
	if err := journal.Ecrire(ctx, s.d.DB, &id, nom, &boitierID, action, detail); err != nil {
		return err
	}
	precisions := map[string]string{"action": mt.Action, "origine": mt.Origine}
	if mt.Moyen == "cle" {
		precisions["moyen"] = mt.Moyen
	}
	s.publier(boitierID, evenements.Evenement{
		Type: evenements.BoitierTechnicien, Quand: time.Now(), BoitierID: &boitierID, SujetID: &id, ActeurID: &id, Acteur: nom,
		Detail: precisions,
	})
	return nil
}

// refuser logs a refused PIN, attached to the user whose identifier was
// entered if it exists, and publishes boitier.pin_refuse at the third
// refusal in a row for this identifier on this box.
func (s *service) refuser(ctx context.Context, boitierID int64, mt agentproto.ModeTechnicien) error {
	identifiant := strings.ToLower(mt.Identifiant)
	var acteurID *int64
	var id int64
	var acteur string
	err := s.d.DB.QueryRowContext(ctx, `SELECT id, nom FROM utilisateurs WHERE lower(identifiant) = ?`, identifiant).Scan(&id, &acteur)
	switch {
	case err == nil:
		acteurID = &id
	case errors.Is(err, sql.ErrNoRows):
		if acteur, err = nomBoitier(ctx, s.d.DB, boitierID); err != nil {
			return err
		}
	default:
		return err
	}
	if err := journal.Ecrire(ctx, s.d.DB, acteurID, acteur, &boitierID, "journal.technician_pin_refused",
		fmt.Sprintf("%s · %s", mt.Identifiant, detailAnnonce(mt, reglages.Fuseau(ctx, s.d)))); err != nil {
		return err
	}

	s.mu.Lock()
	runs := s.refus[boitierID]
	if runs == nil {
		runs = map[string]int{}
		s.refus[boitierID] = runs
	}
	if _, ok := runs[identifiant]; !ok && len(runs) >= refusParBoitier {
		evincer(runs)
	}
	runs[identifiant]++
	alerte := runs[identifiant] >= refusDeSuite
	if alerte {
		delete(runs, identifiant)
	}
	s.mu.Unlock()
	if alerte {
		s.publier(boitierID, evenements.Evenement{
			Type: evenements.BoitierPINRefuse, Quand: time.Now(), BoitierID: &boitierID, SujetID: acteurID, Acteur: acteur,
			Detail: map[string]string{"identifiant": identifiant, "refus": fmt.Sprint(refusDeSuite)},
		})
	}
	return nil
}

// evincer drops one of the shortest runs, to make room for a new
// identifier. The event budget of the box is kept apart: evicting gives
// none of it back.
func evincer(runs map[string]int) {
	cle, court, vu := "", 0, false
	for k, n := range runs {
		if !vu || n < court {
			cle, court, vu = k, n, true
		}
	}
	delete(runs, cle)
}

// detailAnnonce returns the origin and the time announced by the box, in
// the hub's time zone.
func detailAnnonce(mt agentproto.ModeTechnicien, loc *time.Location) string {
	if mt.Quand == 0 {
		return mt.Origine
	}
	return mt.Origine + " · " + time.Unix(mt.Quand, 0).In(loc).Format("2006-01-02 15:04:05 MST")
}

func nomBoitier(ctx context.Context, db *sql.DB, boitierID int64) (string, error) {
	var nom string
	err := db.QueryRowContext(ctx, `SELECT nom FROM boitiers WHERE id = ?`, boitierID).Scan(&nom)
	return nom, err
}
