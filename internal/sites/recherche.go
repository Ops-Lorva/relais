package sites

import (
	"net/http"
	"regexp"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/selecteur"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// nomSelecteur borne le préfixe des champs d'un sélecteur.
var nomSelecteur = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// rechercher sert GET /sites/search (admin) au sélecteur de sites et de
// groupes (selecteur.js) : un fragment HTML, jamais une page.
//
//   - sans vue : propositions pour q (gabarit selecteur-resultats) ;
//   - vue=corps : corps du sélecteur après l'action a (« +g3 », « -s4 »).
//
// nom : préfixe des champs ; types : gs, g ou s ; deja : sélection
// courante (« g1,s7 »).
func rechercher(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	p := r.URL.Query()
	nom := p.Get("nom")
	if !nomSelecteur.MatchString(nom) {
		nom = "sel"
	}
	ctx := r.Context()
	sel := selecteur.LireDeja(p.Get("deja"))
	gabarit := "selecteur-resultats"
	if p.Get("vue") == "corps" {
		gabarit = "selecteur-corps"
		var err error
		if sel, err = selecteur.AppliquerTypes(ctx, d, p.Get("types"), sel, p.Get("a")); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	s, err := selecteur.Construire(ctx, d, nom, p.Get("types"), sel)
	if err == nil && gabarit == "selecteur-resultats" {
		err = s.Ouvrir(ctx, d, p.Get("q"))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	h, err := ui.Fragment(r, gabarits, "liste", gabarit, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(h))
}
