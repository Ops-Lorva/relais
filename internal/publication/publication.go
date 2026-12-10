// Package publication holds the hub's publishing keys, the signing of the
// scripts (by the hub or offline), their publication to the whole fleet or
// a selection, the distribution of the list to the boxes (scripts
// message) and the download of the signed archives.
//
// The hub's private key is never in clear: sealed by the master key (kdf
// "maitre"), opened at each signature by an admin with recent elevation,
// and erased as soon as the signature is done. An older key, encrypted by
// passphrase, still opens with its passphrase. A key can only be replaced
// by a rotation signed by the previous one (docs/en/signing.md).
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

// ErrNonSigne: the script has no signature.
var ErrNonSigne = errors.New("publication: script non signé")

// Register mounts the actions of /settings/signing (the Signature card is
// in Réglages › Sources et signature) and the signing and publication
// actions of a script (/scripts/{id}/publications/new, removal); sends
// cle_publication then the list of scripts at each connection of an agent
// 0.5.0 or later, and listens to scripts.ok and confiance.etat.
func Register(mux *http.ServeMux, d *app.Deps) {
	demarrer(d)
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return gerer(auth.ExigerElevation(d, avec(h)))
	}
	mux.HandleFunc("GET /settings/signing", gerer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/sources", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("POST /settings/signing/create", eleve(creerHTTP))
	mux.HandleFunc("POST /settings/signing/declare", eleve(declarerHTTP))
	mux.HandleFunc("POST /settings/signing/rotate", eleve(tournerHTTP))
	mux.HandleFunc("GET /scripts/{id}/publications/new", gerer(avec(pagePublier)))
	mux.HandleFunc("POST /scripts/{id}/publications/new", eleve(publierHTTP))
	mux.HandleFunc("POST /scripts/{id}/publications/{pub}/withdraw", eleve(retirerHTTP))
}
