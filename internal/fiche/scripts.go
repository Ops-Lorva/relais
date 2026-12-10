package fiche

import (
	"context"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Tabs of the Scripts section.
const (
	OngletCatalogue  = "catalogue"
	OngletOperations = "operations"
	OngletExecutions = "executions"
	OngletFichiers   = "fichiers"
)

// OngletsScripts returns the tabs of the Scripts section for u, actif
// marked: Catalogue (non-removed scripts and scripts of the active
// sources), Opérations (pending for the customer on the visible boxes)
// Exécutions and, if there are any, Fichiers (those of the active
// sources).
func OngletsScripts(ctx context.Context, d *app.Deps, u *app.Utilisateur, actif string) ([]ui.Onglet, error) {
	var catalogue, operations, fichiers int
	err := d.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM scripts WHERE retire_le IS NULL) +
		(SELECT COUNT(*) FROM source_elements e JOIN sources s ON s.id = e.source_id
			WHERE s.active = 1 AND e.disparu_le IS NULL AND e.type = 'script'),
		(SELECT COUNT(*) FROM source_elements e JOIN sources s ON s.id = e.source_id
			WHERE s.active = 1 AND e.disparu_le IS NULL AND e.type = 'fichier')`).Scan(&catalogue, &fichiers)
	if err != nil {
		return nil, err
	}
	filtre, args := auth.FiltreBoitiers(u, "b")
	err = d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM operations o JOIN boitiers b ON b.id = o.boitier_id
		WHERE o.annulee_le IS NULL AND o.lancee_le IS NULL AND o.terminee_le IS NULL AND o.jusqua > ? AND `+filtre,
		append([]any{time.Now().Unix()}, args...)...).Scan(&operations)
	if err != nil {
		return nil, err
	}
	compte := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	langue := i18n.LangueDe(ctx)
	o := []ui.Onglet{
		{Libelle: i18n.T(langue, "ui.scripts.catalogue"), URL: "/scripts", Compte: compte(catalogue), On: actif == OngletCatalogue},
		{Libelle: i18n.T(langue, "ui.scripts.operations"), URL: "/operations", Compte: compte(operations), On: actif == OngletOperations},
		{Libelle: i18n.T(langue, "ui.scripts.executions"), URL: "/executions", On: actif == OngletExecutions},
	}
	if fichiers > 0 || actif == OngletFichiers {
		o = append(o, ui.Onglet{Libelle: i18n.T(langue, "ui.scripts.files"), URL: "/scripts/files", Compte: compte(fichiers), On: actif == OngletFichiers})
	}
	return o, nil
}

// BoitierLancable is a box on which to launch a script now.
type BoitierLancable struct {
	ID        int64
	Nom, Site string
}

// BoitiersLancables returns, by name, the boxes visible to u,
// non-revoked, online, whose agent serves the scripts.
func BoitiersLancables(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]BoitierLancable, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, IFNULL(b.nom, ''), IFNULL(s.nom, ''), IFNULL(b.version_agent, '')
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
		WHERE b.revoque_le IS NULL AND `+filtre+` ORDER BY b.nom COLLATE NOCASE, b.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []BoitierLancable
	for rows.Next() {
		var b BoitierLancable
		var version string
		if err := rows.Scan(&b.ID, &b.Nom, &b.Site, &version); err != nil {
			return nil, err
		}
		if d.Agents.EnLigne(b.ID) && !agentproto.AgentSansScripts(version) {
			l = append(l, b)
		}
	}
	return l, rows.Err()
}
