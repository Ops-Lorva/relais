package techniciens

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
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

// refusCle identifies a run of refusals: a identifier entered on a box.
type refusCle struct {
	boitierID   int64
	identifiant string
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
	delete(s.refus, refusCle{boitierID, strings.ToLower(mt.Identifiant)})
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
	s.d.Evenements.Publier(evenements.Evenement{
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

	cle := refusCle{boitierID, identifiant}
	s.mu.Lock()
	s.refus[cle]++
	alerte := s.refus[cle] >= refusDeSuite
	if alerte {
		delete(s.refus, cle)
	}
	s.mu.Unlock()
	if alerte {
		s.d.Evenements.Publier(evenements.Evenement{
			Type: evenements.BoitierPINRefuse, Quand: time.Now(), BoitierID: &boitierID, SujetID: acteurID, Acteur: acteur,
			Detail: map[string]string{"identifiant": identifiant, "refus": fmt.Sprint(refusDeSuite)},
		})
	}
	return nil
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
