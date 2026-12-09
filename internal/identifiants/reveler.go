package identifiants

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// BlocValeurs est le bloc des valeurs d'un identifiant (gabarit
// « valeurs ») : colonnes définies, masquées ; Adresse est le POST qui
// les révèle.
type BlocValeurs struct {
	Adresse string
	Champs  []string
}

// Valeurs rend le bloc des valeurs de i dans le site s.
func (i Identifiant) Valeurs(s site) BlocValeurs {
	v := BlocValeurs{Adresse: s.Chemin() + "/" + strconv.FormatInt(i.ID, 10) + "/reveal"}
	for _, c := range champs {
		if i.Definis[c.Colonne] {
			v.Champs = append(v.Champs, c.Colonne)
		}
	}
	return v
}

// ValeursDuSite rend le bloc des valeurs de l'identifiant id pour une page
// du site siteID (la fiche d'un équipement) : les champs définis et
// l'adresse qui les révèle, jamais une valeur. Faux : identifiant inconnu,
// retiré ou d'un autre site.
func ValeursDuSite(ctx context.Context, d *app.Deps, siteID, id int64) (BlocValeurs, bool) {
	i, err := lire(ctx, d, id)
	if err != nil || i.site == nil || *i.site != siteID {
		return BlocValeurs{}, false
	}
	return i.Valeurs(site{ID: siteID}), true
}

// revelerPage sert POST /sites/{id}/credentials/{cid}/reveal, sous
// élévation : les valeurs de l'identifiant pour tout utilisateur qui voit
// son site (sinon 404, comme la liste), en JSON jamais gardé
// (no-store). Chaque révélation est journalisée : qui, quel identifiant,
// quel site, jamais une valeur. Les pages GET n'en portent aucune.
func revelerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, i, ok := lireID(w, r, d)
	if !ok {
		return
	}
	v, err := ouvrir(r.Context(), d, i.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer clear(v)
	u := app.UtilisateurDe(r.Context())
	var boitier *int64
	if i.BoitierID != 0 {
		boitier = &i.BoitierID
	}
	if err := journal.Ecrire(r.Context(), d.DB, &u.ID, u.Nom, boitier, "journal.credential_revealed", i.Nom+" · "+s.Nom); err != nil {
		// Pas de révélation sans trace.
		erreurInterne(w, r, err)
		return
	}
	rep := struct {
		Valeurs map[string]string `json:"valeurs"`
	}{map[string]string{}}
	for _, c := range champs {
		if val, ok := v[c.Cle]; ok {
			rep.Valeurs[c.Colonne] = val
		}
	}
	defer clear(rep.Valeurs)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := json.NewEncoder(w).Encode(rep); err != nil {
		log.Printf("identifiants: révélation de %d : %v", i.ID, err)
	}
}
