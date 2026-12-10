package sites

import (
	"database/sql"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// acces is a row of the Accès tab: an account and through what it sees
// the site (all sites, a group, a direct access, or the default site,
// open to all technicians). An account that sees it through several
// paths has one row per path; at the default site, only one.
type acces struct {
	ID          int64
	Nom, Role   string
	Actif       bool
	Tous        bool
	Techniciens bool
	GroupeID    int64
	Groupe      string
}

type vueAcces struct {
	Tete   fiche.TeteSite
	Lignes []acces
}

// pageAcces serves GET /sites/{id}/access.
func pageAcces(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	t, ok := tete(w, r, d, "access")
	if !ok {
		return
	}
	v := vueAcces{Tete: t}
	// Per account: all sites, then the groups by name, then the direct
	// access. Default site: every other account, "all technicians".
	autres := `SELECT u.id, u.nom, u.role, u.actif, 0, 0, IFNULL(o.groupe_id, 0), IFNULL(g.nom, '') FROM sites_ouverts o
			JOIN utilisateurs u ON u.id = o.utilisateur_id LEFT JOIN groupes_sites g ON g.id = o.groupe_id
			WHERE o.site_id = ? AND u.role <> 'admin' AND u.tous_sites = 0`
	args := []any{t.ID}
	if t.ParDefaut {
		autres = `SELECT u.id, u.nom, u.role, u.actif, 0, 1, 0, '' FROM utilisateurs u
			WHERE u.role <> 'admin' AND u.tous_sites = 0`
		args = nil
	}
	if err := parcourir(r.Context(), d, `SELECT id, nom, role, actif, tous, techniciens, groupe_id, groupe FROM (
		SELECT u.id, u.nom, u.role, u.actif, 1 AS tous, 0 AS techniciens, 0 AS groupe_id, '' AS groupe FROM utilisateurs u
			WHERE u.role = 'admin' OR u.tous_sites = 1
		UNION ALL
		`+autres+`
		) ORDER BY nom COLLATE NOCASE, id, tous DESC, groupe = '', groupe COLLATE NOCASE`, args, func(rows *sql.Rows) error {
		var a acces
		if err := rows.Scan(&a.ID, &a.Nom, &a.Role, &a.Actif, &a.Tous, &a.Techniciens, &a.GroupeID, &a.Groupe); err != nil {
			return err
		}
		v.Lignes = append(v.Lignes, a)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "acces", ui.Page{Titre: t.Nom, Nav: "sites", Donnees: v})
}
