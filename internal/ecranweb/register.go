// Package ecranweb : onglet Web d'un boîtier. La page d'un équipement du
// site s'ouvre dans un navigateur du boîtier, dont l'écran est affiché
// ici (RFB) : rien de l'équipement n'est chargé par le navigateur du
// technicien, et le boîtier ne garde ni profil ni mot de passe.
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

// Register monte les routes du paquet et enregistre ses écrans auprès
// d'acces, qui ferme ceux d'un utilisateur qui perd l'accès à un boîtier.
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

// ecrans tient les écrans ouverts.
type ecrans struct {
	d       *app.Deps
	mu      sync.Mutex
	ouverts map[*ecran]struct{}
}

// ecran est un écran ouvert par un utilisateur sur un boîtier.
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

// FermerUtilisateur ferme les écrans de l'utilisateur sur les boîtiers
// que garder refuse (acces.Fermeur) et rend leur nombre.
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
