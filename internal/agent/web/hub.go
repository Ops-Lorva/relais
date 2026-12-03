package web

import (
	"context"
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// delaiAppairage borne l'appel au hub pendant l'appairage.
const delaiAppairage = 30 * time.Second

func monterHub(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /hub", func(w http.ResponseWriter, r *http.Request) { a.pageHub(w, r, Page{}) })
	mux.HandleFunc("POST /hub/appairer", a.appairer)
}

type donneesHub struct {
	Hub local.EtatHub
	// Cause est la clé de traduction de la cause d'un tunnel inactif.
	Cause string
	URL   string // URL saisie, gardée après un refus
}

// causes : etat.tunnel.cause → clé de traduction.
var causes = map[string]string{
	"udp_bloque": "box.hub.cause.udp",
	"noyau":      "box.hub.cause.kernel",
	"config":     "box.hub.cause.config",
}

func (a *appli) pageHub(w http.ResponseWriter, r *http.Request, p Page) {
	h := a.s.Hub()
	d := donneesHub{Hub: h, Cause: causes[h.Cause], URL: r.PostFormValue("url")}
	if p.Message == "" && r.URL.Query().Get("ok") == "appairage" {
		p.Message = i18n.T(langueDe(r), "box.hub.paired")
	}
	p.Titre, p.Nav, p.Donnees = "box.hub.title", "hub", d
	a.afficher(w, r, "hub", p)
}

// appairer appaire un boîtier non provisionné par l'URL du hub et un code.
func (a *appli) appairer(w http.ResponseWriter, r *http.Request) {
	if a.s.Hub().Provisionne {
		a.pageHub(w, r, Page{Message: i18n.T(langueDe(r), "box.hub.already_paired"), Erreur: true, Code: http.StatusConflict})
		return
	}
	ctx, fin := context.WithTimeout(r.Context(), delaiAppairage)
	defer fin()
	if err := a.s.Appairer(ctx, r.PostFormValue("url"), r.PostFormValue("code")); err != nil {
		a.pageHub(w, r, Page{Message: i18n.T(langueDe(r), "box.hub.refused", err.Error()), Erreur: true})
		return
	}
	http.Redirect(w, r, "/hub?ok=appairage", http.StatusSeeOther)
}
