package web

import (
	"context"
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// delaiAppairage bounds the call to the hub during pairing.
const delaiAppairage = 30 * time.Second

func monterHub(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /hub", func(w http.ResponseWriter, r *http.Request) { a.pageHub(w, r, Page{}) })
	mux.HandleFunc("POST /hub/appairer", a.appairer)
}

type donneesHub struct {
	Hub local.EtatHub
	// Cause is the translation key of an inactive tunnel's cause.
	Cause string
	URL   string // URL typed, kept after a refusal
}

// causes: etat.tunnel.cause → translation key.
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

// appairer pairs a non-provisioned box with the hub's URL and a code.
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
