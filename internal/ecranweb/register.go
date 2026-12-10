// Package ecranweb: a box's Web tab. A site device's page opens in a
// browser on the box, whose screen is displayed here (RFB): nothing of the
// device is loaded by the technician's browser, and the box keeps neither
// profile nor password.
package ecranweb

import (
	"embed"
	"net/http"
	"sync"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register mounts the package's routes and registers its screens with
// acces, which closes those of a user who loses access to a box.
func Register(mux *http.ServeMux, d *app.Deps) {
	e := &ecrans{d: d, ouverts: map[*ecran]struct{}{}}
	acces.Enregistrer(e)
	mux.HandleFunc("GET /devices/{id}/web", e.page)
	mux.HandleFunc("GET /ws/web", e.servir())
}

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// ecrans holds the open screens.
type ecrans struct {
	d       *app.Deps
	mu      sync.Mutex
	ouverts map[*ecran]struct{}
}

// ecran is a screen opened by a user on a box.
type ecran struct {
	utilisateurID, boitierID int64
	fermer                   func(cle string)
}

var _ acces.Fermeur = (*ecrans)(nil)

func (e *ecrans) ajouter(x *ecran) {
	e.mu.Lock()
	e.ouverts[x] = struct{}{}
	e.mu.Unlock()
}

func (e *ecrans) retirer(x *ecran) {
	e.mu.Lock()
	delete(e.ouverts, x)
	e.mu.Unlock()
}

// FermerUtilisateur closes the user's screens on the boxes that garder
// refuses (acces.Fermeur) and returns their number.
func (e *ecrans) FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int {
	e.mu.Lock()
	var l []*ecran
	for x := range e.ouverts {
		if x.utilisateurID == utilisateurID && !garder(x.boitierID) {
			l = append(l, x)
		}
	}
	e.mu.Unlock()
	for _, x := range l {
		x.fermer("web.end.access")
	}
	return len(l)
}
