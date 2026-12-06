// Package console : console série et shell du boîtier dans le navigateur,
// une seule personne au clavier, et enregistrement chiffré des sessions en
// asciicast v2.
package console

import (
	"embed"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register monte les routes du paquet et enregistre ses salles auprès
// d'acces, qui ferme les terminaux d'un utilisateur qui perd l'accès à un
// boîtier.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := NouvellesSalles(d)
	acces.Enregistrer(s)
	monter(mux, d, s)
}

// monter monte les routes sur les salles s.
func monter(mux *http.ServeMux, d *app.Deps, s *Salles) {
	mux.HandleFunc("GET /ws/terminal", terminal(s))
	mux.HandleFunc("GET /devices/{id}/terminal", pageTerminal(d, s))
	mux.HandleFunc("GET /devices/{id}/shell", redirigerShell)
	brancher(d, s)
}

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")
