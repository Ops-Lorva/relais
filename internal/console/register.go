// Package console: the box's serial console and shell in the browser, a
// single person at the keyboard, and encrypted recording of the sessions
// in asciicast v2.
package console

import (
	"embed"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register mounts the package's routes and registers its rooms with
// acces, which closes the terminals of a user who loses access to a box.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := NouvellesSalles(d)
	acces.Enregistrer(s)
	monter(mux, d, s)
}

// monter mounts the routes on rooms s.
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
