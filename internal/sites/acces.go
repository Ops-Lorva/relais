package sites

import (
	"database/sql"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// acces est une ligne de l'onglet Accès : un compte et ce par quoi il voit
// le site (tous les sites, un groupe, ou un accès direct). Un compte qui
// le voit par plusieurs chemins a une ligne par chemin.
type acces struct {
	ID        int64
	Nom, Role string
	Actif     bool
	Tous      bool
	GroupeID  int64
	Groupe    string
}

type vueAcces struct {
	Tete   fiche.TeteSite
	Lignes []acces
}

// pageAcces sert GET /sites/{id}/access.
func pageAcces(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	t, ok := tete(w, r, d, "access")
	if !ok {
		return
	}
	v := vueAcces{Tete: t}
	// Par compte : tous les sites, puis les groupes par nom, puis l'accès
	// direct.
	if err := parcourir(r.Context(), d, `SELECT id, nom, role, actif, tous, groupe_id, groupe FROM (
		SELECT u.id, u.nom, u.role, u.actif, 1 AS tous, 0 AS groupe_id, '' AS groupe FROM utilisateurs u
			WHERE u.role = 'admin' OR u.tous_sites = 1
		UNION ALL
		SELECT u.id, u.nom, u.role, u.actif, 0, IFNULL(o.groupe_id, 0), IFNULL(g.nom, '') FROM sites_ouverts o
			JOIN utilisateurs u ON u.id = o.utilisateur_id LEFT JOIN groupes_sites g ON g.id = o.groupe_id
			WHERE o.site_id = ? AND u.role <> 'admin' AND u.tous_sites = 0
		) ORDER BY nom COLLATE NOCASE, id, tous DESC, groupe = '', groupe COLLATE NOCASE`, []any{t.ID}, func(rows *sql.Rows) error {
		var a acces
		if err := rows.Scan(&a.ID, &a.Nom, &a.Role, &a.Actif, &a.Tous, &a.GroupeID, &a.Groupe); err != nil {
			return err
		}
		v.Lignes = append(v.Lignes, a)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "acces", ui.Page{Titre: t.Nom, Nav: "sites", Donnees: v, Refaite: true})
}
