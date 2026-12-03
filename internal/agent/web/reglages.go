package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// dureePreference : un an pour le thème et la langue.
const dureePreference = 365 * 24 * time.Hour

func monterReglages(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /reglages", a.pageReglages)
	mux.HandleFunc("POST /reglages/theme", func(w http.ResponseWriter, r *http.Request) {
		preference(w, r, cookieTheme, r.PostFormValue("theme"), themes)
	})
	mux.HandleFunc("POST /reglages/langue", func(w http.ResponseWriter, r *http.Request) {
		preference(w, r, cookieLangue, r.PostFormValue("langue"), i18n.Langues)
	})
}

type donneesReglages struct {
	R agentproto.Reglages
	// Installation : aucun réglage reçu du hub, les valeurs sont celles
	// d'install.sh.
	Installation bool
	Themes       []string
}

// pageReglages montre les réglages du hub en lecture seule (jamais le mot
// de passe du Wi‑Fi), et le thème et la langue, seuls réglages locaux.
func (a *appli) pageReglages(w http.ResponseWriter, r *http.Request) {
	rg := a.s.Reglages()
	rg.WifiMotDePasse = ""
	a.afficher(w, r, "reglages", Page{Titre: "box.settings.title", Nav: "reglages",
		Donnees: donneesReglages{R: rg, Installation: rg.Version == 0, Themes: themes}})
}

// preference pose le cookie nom à valeur, prise dans permises.
func preference(w http.ResponseWriter, r *http.Request, nom, valeur string, permises []string) {
	if !slices.Contains(permises, valeur) {
		mauvaiseRequete(w, r, nil)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: nom, Value: valeur, Path: "/", MaxAge: int(dureePreference / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: interfaceDe(r.Context()) == interfaceEth0,
	})
	http.Redirect(w, r, "/reglages", http.StatusSeeOther)
}
