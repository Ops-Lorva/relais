package identifiants

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Ancienne est une valeur remplacée ou effacée d'un identifiant, sans la
// valeur : son champ (colonne), la date et l'auteur du changement.
type Ancienne struct {
	ID    int64
	Champ string
	Le    int64
	Par   string
}

// Cle rend la clé de la valeur dans la réponse de la révélation.
func (a Ancienne) Cle() string { return "h" + strconv.FormatInt(a.ID, 10) }

// vueHistorique est la carte des anciennes valeurs (gabarit
// « historique ») ; Adresse est le POST qui les révèle, vide si le compte
// n'a pas le droit de voir les mots de passe.
type vueHistorique struct {
	Adresse   string
	Anciennes []Ancienne
}

// anciennes rend les anciennes valeurs de l'identifiant id, de la plus
// récente à la plus vieille.
func anciennes(ctx context.Context, d *app.Deps, id int64) ([]Ancienne, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, champ, remplace_le, remplace_par_nom FROM identifiants_historique
		WHERE identifiant_id = ? ORDER BY remplace_le DESC, id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Ancienne
	for rows.Next() {
		var a Ancienne
		if err := rows.Scan(&a.ID, &a.Champ, &a.Le, &a.Par); err != nil {
			return nil, err
		}
		l = append(l, a)
	}
	return l, rows.Err()
}

// revelerHistorique sert POST /sites/{id}/credentials/{cid}/history/reveal,
// sous élévation : les anciennes valeurs de l'identifiant, en JSON jamais
// gardé. Chaque révélation est journalisée, sans aucune valeur.
func revelerHistorique(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, i, ok := lireID(w, r, d)
	if !ok {
		return
	}
	rows, err := d.DB.QueryContext(r.Context(), `SELECT id, valeur FROM identifiants_historique WHERE identifiant_id = ?`, i.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	rep := struct {
		Valeurs map[string]string `json:"valeurs"`
	}{map[string]string{}}
	defer clear(rep.Valeurs)
	for rows.Next() {
		a := Ancienne{}
		var scelle []byte
		if err := rows.Scan(&a.ID, &scelle); err != nil {
			erreurInterne(w, r, err)
			return
		}
		clair, err := d.Cles.Ouvrir(scelle)
		if err != nil {
			erreurInterne(w, r, fmt.Errorf("identifiants: historique %d illisible", a.ID)) // jamais la valeur
			return
		}
		rep.Valeurs[a.Cle()] = string(clair)
		clear(clair)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(r.Context())
	var boitier *int64
	if i.BoitierID != 0 {
		boitier = &i.BoitierID
	}
	if err := journal.Ecrire(r.Context(), d.DB, &u.ID, u.Nom, boitier, "journal.credential_history_revealed", i.Nom+" · "+s.Nom); err != nil {
		// Pas de révélation sans trace.
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := json.NewEncoder(w).Encode(rep); err != nil {
		log.Printf("identifiants: historique de %d : %v", i.ID, err)
	}
}
