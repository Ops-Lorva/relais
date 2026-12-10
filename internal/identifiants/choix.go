package identifiants

import (
	"context"
	"database/sql"
	"log"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Choisir returns the credentials usable by u for the given box and port
// (port "": none), the most specific first (port, box, site), and the id
// offered by default: the first (0: none). Never a global one, archived
// since 0.7 (red team J6: it only went out chosen by a human; it now only
// exists copied into a site). Option.Valeur is the decimal id,
// Option.Groupe the scope. A box unknown or of a site u does not see:
// none.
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
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, portee FROM identifiants WHERE retire_le IS NULL AND archive_le IS NULL AND (
		(portee = 'site' AND site_id = ?) OR (portee = 'boitier' AND boitier_id = ?)
		OR (portee = 'port' AND boitier_id = ? AND port_id = ?))
		ORDER BY CASE portee WHEN 'port' THEN 0 WHEN 'boitier' THEN 1 ELSE 2 END, nom COLLATE NOCASE, id`,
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
		if defaut == 0 {
			defaut = id
		}
		opts = append(opts, formulaire.Option{Valeur: strconv.FormatInt(id, 10), Libelle: nom,
			Groupe: i18n.TC(ctx, "credentials.scope."+portee)})
	}
	if err := rows.Err(); err != nil {
		log.Printf("identifiants: choix : %v", err)
		return nil, 0
	}
	return opts, defaut
}

// CoffrePermis says whether u can carry a vault credential to a
// connection: declared on the box (its ports, the devices of its
// inventory), or any connection for whoever manages the declared
// addresses (adresses.gerer right). To a freely entered
// address, a technician enters the credential by hand: a
// vault credential does not go to a host of their
// choice (red team J5, docs/en/scripts.md).
func CoffrePermis(u *app.Utilisateur, declaree bool) bool {
	return u != nil && (declaree || u.Peut(droits.AdressesGerer))
}
