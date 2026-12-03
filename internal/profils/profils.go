// Package profils tient, côté hub, les profils réseau des boîtiers et les
// modèles par site (table profils_reseau), les pousse par le lien agent
// (profils, profil.activer, profil.confirmer) et reçoit profils.ok,
// profil.etat et profil.local. Tâche 13.
package profils

import (
	"context"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Register monte les pages et actions des profils.
func Register(mux *http.ServeMux, d *app.Deps) {}

// Demarrer abonne le paquet aux connexions et messages des boîtiers et
// pousse les listes de profils, jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {}
