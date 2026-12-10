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

// BlocValeurs is the block of a credential's values ("valeurs"
// template): defined columns, masked; Adresse is the POST that reveals
// them.
type BlocValeurs struct {
	Adresse string
	Champs  []string
}

// Valeurs returns the block of i's values in site s.
func (i Identifiant) Valeurs(s site) BlocValeurs {
	v := BlocValeurs{Adresse: s.Chemin() + "/" + strconv.FormatInt(i.ID, 10) + "/reveal"}
	for _, c := range champs {
		if i.Definis[c.Colonne] {
			v.Champs = append(v.Champs, c.Colonne)
		}
	}
	return v
}

// ValeursDuSite returns the block of the values of credential id for a
// page of site siteID (a device's sheet): the defined fields and the
// address that reveals them, never a value. False: credential unknown,
// removed or of another site.
func ValeursDuSite(ctx context.Context, d *app.Deps, siteID, id int64) (BlocValeurs, bool) {
	i, err := lire(ctx, d, id)
	if err != nil || i.site == nil || *i.site != siteID {
		return BlocValeurs{}, false
	}
	return i.Valeurs(site{ID: siteID}), true
}

// revelerPage serves POST /sites/{id}/credentials/{cid}/reveal, under
// elevation: the credential's values for any user who sees its site
// (otherwise 404, like the list), in JSON never kept (no-store). Each
// reveal is logged: who, which credential, which site, never a value. The
// GET pages carry none.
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
		// No reveal without a trace.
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
