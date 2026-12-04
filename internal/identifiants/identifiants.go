// Package identifiants est le coffre d'identifiants des équipements :
// valeurs scellées (chiffrement.Trousseau), jamais réaffichées, portée
// globale, site, boîtier ou port console (table identifiants). Les droits
// sont ceux du site : un technicien voit et utilise les identifiants
// globaux et ceux de ses sites ; seul l'admin les crée, les modifie et les
// retire, après élévation.
package identifiants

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

// Register monte /credentials (admin : tout ; technicien : noms des
// identifiants de ses sites).
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return auth.Admin(auth.ExigerElevation(d, avec(h)))
	}
	mux.HandleFunc("GET /credentials", avec(liste))
	mux.HandleFunc("GET /credentials/new", auth.Admin(avec(pageNouveau)))
	mux.HandleFunc("POST /credentials/new", eleve(creerPage))
	mux.HandleFunc("GET /credentials/{id}/edit", auth.Admin(avec(pageModifier)))
	mux.HandleFunc("POST /credentials/{id}/edit", eleve(enregistrer))
	mux.HandleFunc("POST /credentials/{id}/retire", eleve(retirerPage))
}
