// Package ecranweb: a box's Web tab. A site device's page opens in a
// browser on the box, or in relais-screen next to the hub when
// RELAIS_SCREEN_SOCKET is set (engine.go), whose screen is displayed here
// (RFB): nothing of the device is loaded by the technician's browser, and
// neither the box nor the hub keeps a profile or a password. With
// relais-screen's control channel, the tab also gets an address bar, the
// history buttons, the site's credentials typed by the hub (nav.go) and
// the site's bookmarks.
package ecranweb

import (
	"context"
	"embed"
	"net/http"
	"sync"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/screenproto"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register mounts the package's routes and registers its screens with
// acces, which closes those of a user who loses access to a box.
func Register(mux *http.ServeMux, d *app.Deps) {
	var hub *hubScreen
	if d.Cfg.ScreenSocket != "" {
		hub = startHubScreen(d)
	}
	register(mux, d, hub)
}

// register mounts the routes with the hub's engine hub (nil: the boxes'
// only).
func register(mux *http.ServeMux, d *app.Deps, hub *hubScreen) {
	e := &ecrans{d: d, ouverts: map[*ecran]struct{}{}, hub: hub}
	acces.Enregistrer(e)
	d.Evenements.Abonner(e.deplace)
	mux.HandleFunc("GET /devices/{id}/web", e.page)
	mux.HandleFunc("GET /ws/web", e.servir())
	mux.HandleFunc("GET /ws/web/nav", e.servirNav)
	mux.HandleFunc("POST /devices/{id}/web/fill", e.boitierVu(auth.Droit(auth.Droit(auth.ExigerElevation(d, e.remplir(screenproto.OpFill)),
		droits.IdentifiantsVoir), droits.WebOuvrir)))
	mux.HandleFunc("POST /devices/{id}/web/auth", e.boitierVu(auth.Droit(auth.Droit(auth.ExigerElevation(d, e.remplir(screenproto.OpAuth)),
		droits.IdentifiantsVoir), droits.WebOuvrir)))
}

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// ecrans holds the open screens.
type ecrans struct {
	d *app.Deps
	// hub: the hub's engine, nil when off.
	hub     *hubScreen
	mu      sync.Mutex
	ouverts map[*ecran]struct{}
}

// ecran is a screen opened by a user on a box.
type ecran struct {
	utilisateurID, boitierID int64
	fermer                   func(cle string)
	// utilisateur: the account's name; onglet: the id of the tab that
	// opened it (empty for an older page); site: the box's site at the
	// opening.
	utilisateur string
	onglet      string
	site        *int64
	// nav: the control channel, nil without (screen of the box, older
	// relais-screen); toucher records an activity; fin is closed at its
	// end.
	nav     *navigation
	toucher func()
	fin     chan struct{}
}

var _ acces.Fermeur = (*ecrans)(nil)

// opener returns the engine of box id: the hub's when it is on, answers
// and the box relays tcp streams to a device; otherwise the box's for a
// full box; nil for a lite box, which has no screen of its own.
func (e *ecrans) opener(ctx context.Context, id int64, lite bool, version string) screenOpener {
	if e.hub != nil && relays(e.d, id, lite, version) && e.hub.available(ctx) {
		return e.hub
	}
	if lite {
		return nil
	}
	return boxScreen{e.d}
}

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
