package identifiants

import (
	"context"
	"database/sql"
	"log"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Choisir rend les identifiants utilisables par u pour le boîtier et le
// port donnés (port "" : aucun), le plus précis d'abord (port, boîtier,
// site, global), et l'id proposé par défaut : le premier qui n'est pas
// global (0 : aucun). Le global reste proposé, marqué SansDefaut : un
// humain le choisit explicitement (red team J6).
// Option.Valeur est l'id décimal, Option.Groupe la portée. Un boîtier
// inconnu ou d'un site que u ne voit pas : aucun.
func Choisir(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, port string) ([]formulaire.Option, int64) {
	if u == nil {
		return nil, 0
	}
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("identifiants: choix : %v", err)
		}
		return nil, 0
	}
	var siteID *int64
	if site.Valid {
		siteID = &site.Int64
	}
	if !auth.PeutVoirSite(u, siteID) {
		return nil, 0
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, portee FROM identifiants WHERE retire_le IS NULL AND (
		portee = 'global' OR (portee = 'site' AND site_id = ?) OR (portee = 'boitier' AND boitier_id = ?)
		OR (portee = 'port' AND boitier_id = ? AND port_id = ?))
		ORDER BY CASE portee WHEN 'port' THEN 0 WHEN 'boitier' THEN 1 WHEN 'site' THEN 2 ELSE 3 END, nom COLLATE NOCASE, id`,
		site, boitierID, boitierID, port)
	if err != nil {
		log.Printf("identifiants: choix : %v", err)
		return nil, 0
	}
	defer rows.Close()
	var opts []formulaire.Option
	var defaut int64
	for rows.Next() {
		var id int64
		var nom, portee string
		if err := rows.Scan(&id, &nom, &portee); err != nil {
			log.Printf("identifiants: choix : %v", err)
			return nil, 0
		}
		global := portee == PorteeGlobal
		if defaut == 0 && !global {
			defaut = id
		}
		opts = append(opts, formulaire.Option{Valeur: strconv.FormatInt(id, 10), Libelle: nom,
			Groupe: i18n.TC(ctx, "credentials.scope."+portee), SansDefaut: global})
	}
	if err := rows.Err(); err != nil {
		log.Printf("identifiants: choix : %v", err)
		return nil, 0
	}
	return opts, defaut
}

// CoffrePermis dit si u peut porter un identifiant du coffre vers une
// connexion : déclarée sur le boîtier (ses ports, les équipements de son
// inventaire), ou toute connexion pour un admin. Vers une adresse saisie
// librement, un technicien saisit l'identifiant à la main : un
// identifiant du coffre, même global, ne part pas vers un hôte de son
// choix (red team J5, docs/scripts.md).
func CoffrePermis(u *app.Utilisateur, declaree bool) bool {
	return u != nil && (declaree || u.EstAdmin())
}
