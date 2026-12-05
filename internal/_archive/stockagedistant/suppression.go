package stockagedistant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// paramSupprimer est le paramètre du script inventaire-stockage : les
// chemins (Fichier.Chemin) des fichiers à supprimer, séparés par une
// espace.
const paramSupprimer = "supprimer"

// lireEquipement lit l'équipement et la connexion par laquelle le joindre
// : son port console (connexion console la plus récente, à défaut le port
// de l'équipement) ; sans console, aucune (adresseSeule si l'équipement
// n'a que son adresse de gestion).
func lireEquipement(ctx context.Context, d *app.Deps, id int64) (equipement, error) {
	e := equipement{ID: id}
	var site sql.NullInt64
	var port, adresse string
	err := d.DB.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(e.nom, ''), e.serie), IFNULL(e.boitier_id, 0), COALESCE(e.site_id, b.site_id),
		IFNULL(e.famille, ''), e.candidat, IFNULL(e.port_id, ''), IFNULL(e.adresse_gestion, '')
		FROM equipements e LEFT JOIN boitiers b ON b.id = e.boitier_id WHERE e.id = ?`, id).
		Scan(&e.Nom, &e.boitierID, &site, &e.famille, &e.candidat, &port, &adresse)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrIntrouvable
	}
	if err != nil {
		return e, err
	}
	if site.Valid {
		e.siteID = &site.Int64
	}
	var boitier int64
	var p string
	err = d.DB.QueryRowContext(ctx, `SELECT c.boitier_id, c.port_id FROM equipement_connexions c JOIN boitiers b ON b.id = c.boitier_id
		WHERE c.equipement_id = ? AND c.type = 'console' AND c.port_id IS NOT NULL AND b.revoque_le IS NULL
		ORDER BY IFNULL(c.vu_le, 0) DESC LIMIT 1`, id).Scan(&boitier, &p)
	switch {
	case err == nil:
		e.boitierID, e.connexion = boitier, "console:"+p
	case !errors.Is(err, sql.ErrNoRows):
		return e, err
	case port != "":
		e.connexion = "console:" + port
	case adresse != "":
		e.adresseSeule = true
	}
	return e, nil
}

// lancer lance sur l'équipement le script publié du rôle
// inventaire-stockage pour sa famille (décision 4) : sans utilisateur (u
// nil, relecture automatique) ou à la demande de u, à qui l'exécution est
// attribuée. Jamais pour un candidat, ni pendant une opération préparée en
// cours sur le boîtier (décision 5), ni vers un agent antérieur à 0.6.0
// (ErrAgentAncien). Seulement par la console
// (ErrSansConsole) : l'adresse de gestion seule n'est jamais déclarée, un
// identifiant du coffre n'y part donc pas. À la demande de u, la console
// déclarée reçoit l'identifiant d'executions.IdentifiantPour.
func lancer(ctx context.Context, d *app.Deps, u *app.Utilisateur, e equipement, params map[string]string) (string, error) {
	if e.candidat || e.famille == "" || e.boitierID == 0 {
		return "", ErrIndisponible
	}
	if e.adresseSeule {
		return "", ErrSansConsole
	}
	if e.connexion == "" {
		return "", ErrIndisponible
	}
	if occupe, err := OperationLancee(ctx, d, e.boitierID, time.Now()); err != nil {
		return "", err
	} else if occupe {
		return "", ErrOccupe
	}
	var version string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, e.boitierID).Scan(&version); err != nil {
		return "", err
	}
	if agentproto.AgentSansOperations(version) {
		return "", ErrAgentAncien
	}
	script, err := executions.ScriptDeRole(ctx, d, e.boitierID, manifeste.RoleInventaireStockage, e.famille)
	if err != nil {
		return "", err
	}
	if u == nil {
		return executions.LancerSysteme(ctx, d, e.boitierID, script, params, 0, e.connexion, executions.DeclencheurSysteme)
	}
	id, err := executions.LancerPour(ctx, d, u, e.boitierID, script, params, e.connexion)
	if errors.Is(err, executions.ErrRefuse) {
		return "", ErrInterdit
	}
	return id, err
}

// OperationLancee dit si une opération préparée tourne sur le boîtier :
// lancée, ni terminée, ni annulée, ni expirée. Une opération seulement
// préparée, gardée jusqu'à 7 jours sur le boîtier, ne gêne pas les
// relectures (décision 5) ; equipements s'en sert aussi.
func OperationLancee(ctx context.Context, d *app.Deps, boitierID int64, now time.Time) (bool, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM operations WHERE boitier_id = ? AND lancee_le IS NOT NULL
		AND terminee_le IS NULL AND annulee_le IS NULL AND jusqua > ?`, boitierID, now.Unix()).Scan(&n)
	return n > 0, err
}

// Relire relit le stockage de l'équipement sans utilisateur (après une
// opération, toutes les 15 min console libre : appelé par le planificateur
// d'equipements). Rend l'id de l'exécution.
func Relire(ctx context.Context, d *app.Deps, equipementID int64) (string, error) {
	e, err := lireEquipement(ctx, d, equipementID)
	if err != nil {
		return "", err
	}
	return lancer(ctx, d, nil, e, nil)
}

// RelirePour relit le stockage à la demande de u (« Relire » de la page) :
// admin ou technicien du site seulement (ErrInterdit) ; l'exécution lui
// est attribuée.
func RelirePour(ctx context.Context, d *app.Deps, u *app.Utilisateur, equipementID int64) (string, error) {
	e, err := visible(ctx, d, u, equipementID)
	if err != nil {
		return "", err
	}
	if !peutAgir(u, e.siteID) {
		return "", ErrInterdit
	}
	return lancer(ctx, d, u, e, nil)
}

// Supprimer supprime de l'équipement les fichiers choisis (chemins
// Fichier.Chemin) : exige l'accord explicite, et que chacun soit inactif
// dans la dernière lecture ; lance alors le script inventaire-stockage
// avec le paramètre supprimer, qui relit le stockage après, au nom de u.
// u doit être admin ou technicien du site de l'équipement (ErrInterdit) ;
// l'élévation est exigée par la route. Rend l'id de l'exécution.
func Supprimer(ctx context.Context, d *app.Deps, u *app.Utilisateur, equipementID int64, fichiers []string, accord bool) (string, error) {
	e, err := visible(ctx, d, u, equipementID)
	if err != nil {
		return "", err
	}
	if !peutAgir(u, e.siteID) {
		return "", ErrInterdit
	}
	if !accord {
		return "", ErrSansAccord
	}
	if len(fichiers) == 0 {
		return "", ErrAucunFichier
	}
	l, err := Lire(ctx, d, equipementID)
	if err != nil {
		return "", err
	}
	var permis []string
	for _, f := range l.Fichiers {
		if supprimable(f) {
			permis = append(permis, f.Chemin())
		}
	}
	var choisis []string
	for _, c := range fichiers {
		if !slices.Contains(permis, c) {
			return "", fmt.Errorf("%w : %q", ErrNonInactif, c)
		}
		if !slices.Contains(choisis, c) {
			choisis = append(choisis, c)
		}
	}
	liste := strings.Join(choisis, " ")
	id, err := lancer(ctx, d, u, e, map[string]string{paramSupprimer: liste})
	if err != nil {
		return "", err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &e.boitierID, "storage.audit.delete", e.Nom+" : "+liste+" ("+id+")"); err != nil {
		log.Printf("stockagedistant: journal : %v", err)
	}
	return id, nil
}
