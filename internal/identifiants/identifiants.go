// Package identifiants est le coffre d'identifiants des équipements :
// valeurs scellées (chiffrement.Trousseau), jamais dans une page,
// rattachées à un site (et, d'avant la 0.7, à un boîtier ou un port
// console ; table identifiants). Les droits sont ceux du site : quiconque
// voit le site voit les noms de ses identifiants, les utilise et révèle
// leurs valeurs à la demande (POST sous élévation, journalisé, reveler.go) ;
// seul l'admin les crée, les modifie, les retire et range les anciens
// globaux, après élévation. Les pages vivent sous /sites/{id}/credentials ;
// /credentials ne fait plus que rediriger.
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
	// ErrIntrouvable : identifiant inconnu ou retiré.
	ErrIntrouvable = errors.New("identifiants: introuvable")
	// ErrRefuse : l'utilisateur ne voit pas le site de l'identifiant.
	ErrRefuse = errors.New("identifiants: refusé")
	// ErrNomVide : le nom est obligatoire.
	ErrNomVide = errors.New("identifiants: nom obligatoire")
	// ErrPortee : portée inconnue, ou cible absente de la base.
	ErrPortee = errors.New("identifiants: portée ou cible invalide")
)

// Register monte /sites/{id}/credentials (liste et révélation :
// technicien du site, révélation sous élévation ; fiche et écritures :
// admin, élévation) et les redirections de
// /credentials.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	// Un site inexistant ou invisible répond 404 avant tout contrôle de
	// rôle ou d'élévation, comme la liste : rien n'en est dit.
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
	// Révéler : tout utilisateur qui voit le site, sous élévation.
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/history/reveal", siteVu(gerer(auth.Droit(auth.ExigerElevation(d, avec(revelerHistorique)), droits.IdentifiantsVoir))))
	mux.HandleFunc("POST /sites/{id}/credentials/{cid}/reveal", auth.Droit(siteVu(auth.ExigerElevation(d, avec(revelerPage))), droits.IdentifiantsVoir))
	mux.HandleFunc("POST /sites/credentials/file", gerer(auth.ExigerElevation(d, avec(rangerListe))))

	mux.HandleFunc("GET /credentials", versSites)
	mux.HandleFunc("GET /credentials/new", versSites)
	mux.HandleFunc("GET /credentials/{id}/edit", avec(ancienneFiche))
	mux.HandleFunc("POST /credentials/", introuvable)
}
