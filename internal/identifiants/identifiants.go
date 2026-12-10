// Package identifiants is the devices' credential vault: sealed values
// (chiffrement.Trousseau), never in a page, attached to a site (and,
// before 0.7, to a box or a console port; identifiants table). The rights
// are those of the site: whoever sees the site sees the names of its
// credentials, uses them and reveals their values on request (POST under
// elevation, logged, reveler.go); only the admin creates, modifies,
// removes them and files the old globals, after elevation. The pages live
// under /sites/{id}/credentials; /credentials now only redirects.
package identifiants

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

var (
	// ErrIntrouvable: unknown or removed credential.
	ErrIntrouvable = errors.New("identifiants: introuvable")
	// ErrRefuse: the user does not see the credential's site.
	ErrRefuse = errors.New("identifiants: refusé")
	// ErrNomVide: the name is mandatory.
	ErrNomVide = errors.New("identifiants: nom obligatoire")
	// ErrPortee: unknown scope, or target absent from the database.
	ErrPortee = errors.New("identifiants: portée ou cible invalide")
)

// Register mounts /sites/{id}/credentials (list and reveal: technician of
// the site, reveal under elevation; sheet and writes: admin, elevation)
// and the redirects of
// /credentials.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	// A nonexistent or invisible site answers 404 before any role or
	// elevation check, like the list: nothing is said about it.
	siteVu := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := lireSite(w, r, d); ok {
				h(w, r)
			}
		}
	}
	admin := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return siteVu(gerer(avec(h)))
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return siteVu(gerer(auth.ExigerElevation(d, avec(h))))
	}
	mux.HandleFunc("GET /sites/{id}/credentials", avec(liste))
	mux.HandleFunc("GET /sites/{id}/credentials/new", admin(pageNouveau))
	mux.HandleFunc("POST /sites/{id}/credentials/new", eleve(creerPage))
	mux.HandleFunc("GET /sites/{id}/credentials/{cid}", admin(pageModifier))
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}", eleve(enregistrer))
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/retire", eleve(retirerPage))
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/file", eleve(rangerPage))
	// Reveal: any user who sees the site, under elevation.
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/history/reveal", siteVu(gerer(auth.Droit(auth.ExigerElevation(d, avec(revelerHistorique)), droits.IdentifiantsVoir))))
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/reveal", auth.Droit(siteVu(auth.ExigerElevation(d, avec(revelerPage))), droits.IdentifiantsVoir))
	// Browser export: the reveal's right and elevation, for the whole site.
	mux.HandleFunc("POST /sites/{id}/credentials/export", auth.Droit(siteVu(auth.ExigerElevation(d, avec(exporterNavigateur))), droits.IdentifiantsVoir))
	mux.HandleFunc("POST /sites/credentials/file", gerer(auth.ExigerElevation(d, avec(rangerListe))))

	mux.HandleFunc("GET /credentials", versSites)
	mux.HandleFunc("GET /credentials/new", versSites)
	mux.HandleFunc("GET /credentials/{id}/edit", avec(ancienneFiche))
	mux.HandleFunc("POST /credentials/", introuvable)
}
