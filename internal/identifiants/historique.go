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

// Ancienne is a replaced or erased value of a credential, without the
// value: its field (column), the date and the author of the change.
type Ancienne struct {
	ID    int64
	Champ string
	Le    int64
	Par   string
}

// Cle returns the value's key in the reveal response.
func (a Ancienne) Cle() string { return "h" + strconv.FormatInt(a.ID, 10) }

// vueHistorique is the card of the old values ("historique" template);
// Adresse is the POST that reveals them, empty if the account does not
// have the right to see the passwords.
type vueHistorique struct {
	Adresse   string
	Anciennes []Ancienne
}

// anciennes returns the old values of credential id, from the most recent
// to the oldest.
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

// revelerHistorique serves POST /sites/{id}/credentials/{cid}/history/reveal,
// under elevation: the credential's old values, in JSON never kept. Each
// reveal is logged, without any value.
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
			erreurInterne(w, r, fmt.Errorf("identifiants: historique %d illisible", a.ID)) // never the value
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
		// No reveal without a trace.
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
