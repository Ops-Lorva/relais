package boitiers

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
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
		courant, langue := boitierCourant(r), i18n.LangueDe(r.Context())
		unites := make([]ui.Unite, 0, len(bs))
		for _, b := range bs {
			u := ui.Unite{ID: b.ID, Nom: b.Nom, Sous: sous(langue, b), Presence: "off", Selection: b.ID == courant}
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
// « Cabinet Est · rt-cabinet » (nom de l'unique console), « Clinique Nord »
// ou « Sans site ».
func sous(langue string, b boitier) string {
	s := b.Site
	if s == "" {
		s = i18n.T(langue, "devices.no_site")
	}
	ps := b.presents()
	switch {
	case len(ps) > 1:
		return s + " · " + i18n.TN(langue, "devices.rack.consoles", len(ps))
	case len(ps) == 1 && ps[0].NomConsole != "":
		return s + " · " + ps[0].NomConsole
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
