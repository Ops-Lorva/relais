package boitiers

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Baie rend la fonction qui liste les boîtiers visibles dans la baie
// (branchée sur ui.Baie au démarrage).
func Baie(d *app.Deps) func(*http.Request) []ui.Unite {
	return func(r *http.Request) []ui.Unite {
		bs, err := lister(r.Context(), d, app.UtilisateurDe(r.Context()), nil)
		if err != nil {
			log.Printf("boitiers: baie : %v", err)
			return nil
		}
		courant := boitierCourant(r)
		unites := make([]ui.Unite, 0, len(bs))
		for _, b := range bs {
			u := ui.Unite{ID: b.ID, Nom: b.Nom, Sous: sous(b), Presence: "off", Selection: b.ID == courant}
			if b.EnLigne {
				u.Presence = "ok"
			}
			for _, p := range b.Ports {
				u.Ports = append(u.Ports, p.Etat())
			}
			unites = append(unites, u)
		}
		return unites
	}
}

// sous rend la ligne sous le nom : « Clinique Nord · 2 consoles »,
// « Cabinet Est · ISR 4331 », « Clinique Nord » ou « Sans site ».
func sous(b boitier) string {
	s := b.Site
	if s == "" {
		s = "Sans site"
	}
	ps := b.presents()
	switch {
	case len(ps) > 1:
		return s + " · " + strconv.Itoa(len(ps)) + " consoles"
	case len(ps) == 1 && ps[0].Equipement.Modele != "":
		return s + " · " + ps[0].Equipement.Modele
	}
	return s
}

// boitierCourant rend l'identifiant du boîtier de la page /devices/{id}…,
// ou 0.
func boitierCourant(r *http.Request) int64 {
	reste, ok := strings.CutPrefix(r.URL.Path, "/devices/")
	if !ok {
		return 0
	}
	reste, _, _ = strings.Cut(reste, "/")
	id, _ := strconv.ParseInt(reste, 10, 64)
	return id
}
