// Package docsite est la documentation d'un site, saisie à la main : ses
// réseaux (VLAN, sous-réseau, passerelle, plage DHCP), ses Wi-Fi et ses
// équipements (fiche générique, ports et ce qui y est branché). Rien n'y
// est relevé automatiquement. Quiconque voit le site la lit ; le droit
// « Documenter le site » (droits.SiteDocumenter) l'écrit. Les pages
// vivent sous /sites/{id}/networks, /wifi et /equipment.
package docsite

import (
	"embed"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// ErrIntrouvable : réseau ou Wi-Fi inconnu, retiré, ou d'un autre site.
var ErrIntrouvable = errors.New("docsite: introuvable")

// ErrSaisie est une saisie refusée ; Cle est la clé i18n du message.
type ErrSaisie struct{ Cle string }

func (e ErrSaisie) Error() string { return "docsite: " + e.Cle }

// Register monte les pages de la documentation d'un site.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	// Un site inexistant ou invisible répond 404 avant tout contrôle de
	// droit : rien n'en est dit.
	siteVu := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := lireSite(w, r, d); ok {
				h(w, r)
			}
		}
	}
	ecrire := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return siteVu(auth.Droit(avec(h), droits.SiteDocumenter))
	}
	mux.HandleFunc("GET /sites/{id}/networks", avec(listePage))
	mux.HandleFunc("GET /sites/{id}/networks/new", ecrire(reseauPage))
	mux.HandleFunc("POST /sites/{id}/networks/new", ecrire(reseauEnregistrer))
	mux.HandleFunc("GET /sites/{id}/networks/{oid}", avec(reseauVue))
	mux.HandleFunc("GET /sites/{id}/networks/{oid}/edit", ecrire(reseauPage))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/reserve", ecrire(adresseReserver))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/reservations/{rid}/release", ecrire(adresseLiberer))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}", ecrire(reseauEnregistrer))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/retire", ecrire(reseauRetirer))
	mux.HandleFunc("GET /sites/{id}/equipment", avec(equipementsPage))
	mux.HandleFunc("GET /sites/{id}/equipment/new", ecrire(equipementPage))
	mux.HandleFunc("POST /sites/{id}/equipment/new", ecrire(equipementEnregistrer))
	mux.HandleFunc("GET /sites/{id}/equipment/{oid}", avec(equipementPage))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}", ecrire(equipementEnregistrer))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}/ports", ecrire(portsEnregistrer))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}/retire", ecrire(equipementRetirer))
	mux.HandleFunc("GET /sites/{id}/wifi/new", ecrire(wifiPage))
	mux.HandleFunc("POST /sites/{id}/wifi/new", ecrire(wifiEnregistrer))
	mux.HandleFunc("GET /sites/{id}/wifi/{oid}", ecrire(wifiPage))
	mux.HandleFunc("POST /sites/{id}/wifi/{oid}", ecrire(wifiEnregistrer))
	mux.HandleFunc("POST /sites/{id}/wifi/{oid}/retire", ecrire(wifiRetirer))
}
