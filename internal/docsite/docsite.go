// Package docsite est la documentation d'un site, saisie à la main : ses
// réseaux (VLAN, sous-réseau, passerelle, plage DHCP), ses Wi-Fi et ses
// équipements (fiche générique, ports et ce qui y est branché), dont se
// déduit la topologie de son infrastructure. Rien n'y est relevé
// automatiquement. Quiconque voit le site la lit ; le droit
// « Documenter le site » (droits.SiteDocumenter) l'écrit. Les pages
// vivent sous /sites/{id}/networks, /wifi, /equipment, /topology et
// /racks.
package docsite

import (
	"embed"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/oui"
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
	reprendreAutresAdresses(d)
	oui.Demarrer(d.Cfg.Donnees, d.Cfg.URLOUI, func() { completerMarques(d) })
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
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/survey/create", ecrire(releveCreer))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/survey/forget", ecrire(releveOublier))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/reservations/{rid}/release", ecrire(adresseLiberer))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}", ecrire(reseauEnregistrer))
	mux.HandleFunc("POST /sites/{id}/networks/{oid}/retire", ecrire(reseauRetirer))
	mux.HandleFunc("GET /sites/{id}/export.xlsx", avec(exporter))
	mux.HandleFunc("POST /sites/{id}/export.xlsx", avec(exporter))
	mux.HandleFunc("GET /sites/{id}/equipment", avec(equipementsPage))
	mux.HandleFunc("GET /sites/{id}/equipment/new", ecrire(equipementPage))
	mux.HandleFunc("POST /sites/{id}/equipment/new", ecrire(equipementEnregistrer))
	mux.HandleFunc("GET /sites/{id}/equipment/{oid}", avec(equipementPage))
	mux.HandleFunc("GET /sites/{id}/equipment/{oid}/image/{face}", avec(equipementImage))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}", ecrire(equipementEnregistrer))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}/ports", ecrire(portsEnregistrer))
	mux.HandleFunc("POST /sites/{id}/equipment/{oid}/retire", ecrire(equipementRetirer))
	mux.HandleFunc("GET /sites/{id}/topology", avec(topologiePage))
	mux.HandleFunc("GET /sites/{id}/racks", avec(baiesPage))
	mux.HandleFunc("GET /sites/{id}/racks/new", ecrire(baiePage))
	mux.HandleFunc("POST /sites/{id}/racks/new", ecrire(baieEnregistrer))
	mux.HandleFunc("GET /sites/{id}/racks/batch", ecrire(seriePage))
	mux.HandleFunc("POST /sites/{id}/racks/batch", ecrire(serieCreer))
	mux.HandleFunc("GET /sites/{id}/racks/{oid}", avec(baieVue))
	mux.HandleFunc("GET /sites/{id}/racks/{oid}/edit", ecrire(baiePage))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}", ecrire(baieEnregistrer))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/retire", ecrire(baieRetirer))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/place", ecrire(baiePlacer))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/unplace/{eid}", ecrire(baieSortir))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/note", ecrire(baieNoter))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/put", ecrire(baieMettre))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/add", ecrire(baieAjouter))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/move", ecrire(baieDeplacer))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/reserve", ecrire(baieReserver))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/reserve/{rid}/retire", ecrire(baieLiberer))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/photos", ecrire(photoAjouter))
	mux.HandleFunc("GET /sites/{id}/racks/{oid}/photos/{pid}", avec(photoVoir))
	mux.HandleFunc("POST /sites/{id}/racks/{oid}/photos/{pid}/retire", ecrire(photoRetirer))
	mux.HandleFunc("GET /sites/{id}/wifi/new", ecrire(wifiPage))
	mux.HandleFunc("POST /sites/{id}/wifi/new", ecrire(wifiEnregistrer))
	mux.HandleFunc("GET /sites/{id}/wifi/{oid}", ecrire(wifiPage))
	mux.HandleFunc("POST /sites/{id}/wifi/{oid}", ecrire(wifiEnregistrer))
	mux.HandleFunc("POST /sites/{id}/wifi/{oid}/retire", ecrire(wifiRetirer))
}
