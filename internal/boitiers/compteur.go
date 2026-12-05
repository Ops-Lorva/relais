package boitiers

import (
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Compteur rend la fonction qui compte les boîtiers visibles, en ligne et
// hors ligne, pour le compteur du rail (branchée sur ui.CompterBoitiers
// au démarrage). Une
// seule requête légère : elle passe à chaque page.
func Compteur(d *app.Deps) func(*http.Request) ui.CompteBoitiers {
	return func(r *http.Request) ui.CompteBoitiers {
		var p ui.CompteBoitiers
		filtre, args := auth.FiltreBoitiers(app.UtilisateurDe(r.Context()), "b")
		rows, err := d.DB.QueryContext(r.Context(), `SELECT b.id FROM boitiers b WHERE `+filtre+` AND b.revoque_le IS NULL`, args...)
		if err != nil {
			log.Printf("boitiers: compteur du parc : %v", err)
			return p
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				log.Printf("boitiers: compteur du parc : %v", err)
				return ui.CompteBoitiers{}
			}
			if d.Agents.EnLigne(id) {
				p.EnLigne++
			} else {
				p.HorsLigne++
			}
		}
		if err := rows.Err(); err != nil {
			log.Printf("boitiers: compteur du parc : %v", err)
		}
		return p
	}
}
