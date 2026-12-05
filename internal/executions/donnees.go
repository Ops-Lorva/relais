package executions

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// Lignes structurées d'une exécution (execution.donnees, refonte 0.7) :
// le hub ne tient aucun inventaire. @alerte publie equipement.non_revenu
// (la valeur reste : elle est stockée dans les abonnements et les
// webhooks) ; @interface et @vlan d'une lecture lancée par « Lire »
// remplissent les formulaires (lectures, en mémoire) ; @equipement,
// @voisin, @stockage, @fichier, qu'un agent 0.6.1 envoie encore, sont
// ignorées sans erreur. Rien n'est écrit en base.

// alertesMax : alertes publiées par partie, au plus.
const alertesMax = 3

// messageAlerteMax borne le message d'une alerte, en octets.
const messageAlerteMax = 200

// recevoirDonnees traite une partie d'execution.donnees du boîtier.
func (h *hub) recevoirDonnees(boitierID int64, m agentproto.Message) {
	var x agentproto.ExecutionDonnees
	if err := m.Lire(&x); err != nil || !agentproto.IDExecutionValide(x.ID) || len(x.Lignes) > lignes.ParExecutionMax || len(x.Lignes) == 0 {
		return
	}
	ctx := context.Background()
	var boitier int64
	var connexion string
	err := h.d.DB.QueryRowContext(ctx, `SELECT boitier_id, IFNULL(connexion, '') FROM executions WHERE id = ?`, x.ID).Scan(&boitier, &connexion)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && boitier != boitierID) {
		return
	}
	if err != nil {
		log.Printf("executions: données de %s : %v", x.ID, err)
		return
	}
	h.lect.recevoir(x.ID, boitierID, x.Lignes)
	var alertes []string
	for _, l := range x.Lignes {
		if l.Type != lignes.TypeAlerte {
			continue
		}
		if a := propreAlerte(l.Champs["message"]); a != "" && len(alertes) < alertesMax && !slices.Contains(alertes, a) {
			alertes = append(alertes, a)
		}
	}
	if len(alertes) == 0 {
		return
	}
	nom := connexion
	if l, err := connexions.Liste(ctx, h.d, boitierID); err == nil {
		for _, c := range l {
			if c.Valeur == connexion {
				nom = c.Nom
			}
		}
	}
	for _, a := range alertes {
		h.d.Evenements.Publier(evenements.Evenement{Type: evenements.EquipementNonRevenu, Quand: time.Now(), BoitierID: &boitierID, Acteur: "système",
			Detail: map[string]string{"connexion": connexion, "nom": nom, "message": a, "execution": x.ID}})
	}
}

// propreAlerte rend le message d'une alerte sans caractère de contrôle,
// borné à messageAlerteMax octets sur une limite de caractère.
func propreAlerte(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if len(s) <= messageAlerteMax {
		return s
	}
	n := messageAlerteMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
