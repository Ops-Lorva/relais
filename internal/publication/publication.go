// Package publication tient les clés de publication du hub, la signature
// des scripts (par le hub ou hors ligne), leur publication vers tout le
// parc ou une sélection, la distribution de la liste aux boîtiers (message
// scripts) et le téléchargement des archives signées.
//
// La clé privée du hub n'est jamais en clair : scellée par la clé
// maîtresse (kdf « maitre »), ouverte à chaque signature d'un admin avec
// élévation récente, et effacée dès la signature faite. Une clé plus
// ancienne, chiffrée par phrase de passe, s'ouvre encore par sa phrase. Une
// clé ne se remplace que par une rotation signée par la précédente
// (docs/en/signing.md).
package publication

import (
	"embed"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// ErrNonSigne : le script n'a pas de signature.
var ErrNonSigne = errors.New("publication: script non signé")

// Register monte les actions de /settings/signing (la carte Signature est
// dans Réglages › Sources et signature) et les actions de signature et de
// publication d'un script (/scripts/{id}/publications/new, retrait) ; envoie
// cle_publication puis la liste des scripts à chaque connexion d'un agent
// 0.5.0 ou plus, et écoute scripts.ok et confiance.etat.
func Register(mux *http.ServeMux, d *app.Deps) {
	demarrer(d)
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return auth.Admin(auth.ExigerElevation(d, avec(h)))
	}
	mux.HandleFunc("GET /settings/signing", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/sources", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("POST /settings/signing/create", eleve(creerHTTP))
	mux.HandleFunc("POST /settings/signing/declare", eleve(declarerHTTP))
	mux.HandleFunc("POST /settings/signing/rotate", eleve(tournerHTTP))
	mux.HandleFunc("GET /scripts/{id}/publications/new", auth.Admin(avec(pagePublier)))
	mux.HandleFunc("POST /scripts/{id}/publications/new", eleve(publierHTTP))
	mux.HandleFunc("POST /scripts/{id}/publications/{pub}/withdraw", eleve(retirerHTTP))
}
