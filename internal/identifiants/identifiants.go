// Package identifiants est le coffre d'identifiants des équipements :
// valeurs scellées (chiffrement.Trousseau), jamais réaffichées, portée
// globale, site, boîtier ou port console (table identifiants).
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 3. D'ici là, le
// coffre est vide et rien ne s'en lit.
package identifiants

import (
	"context"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/formulaire"
)

// ErrNonImplemente : bouchon, tâche 3 du jalon 5.
var ErrNonImplemente = errors.New("identifiants: non implémenté")

// Register monte /credentials (admin : tout ; technicien : noms des
// identifiants de ses sites).
func Register(mux *http.ServeMux, d *app.Deps) {}

// Choisir rend les identifiants utilisables par u pour le boîtier et le
// port donnés (port "" : aucun), le plus précis d'abord (port, boîtier,
// site, global), et l'id proposé par défaut (0 : aucun). Option.Valeur est
// l'id décimal.
func Choisir(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, port string) ([]formulaire.Option, int64) {
	return nil, 0
}

// Secrets rend les valeurs de l'identifiant id, après vérification du
// droit de u, clés = agentproto.ChampUser, ChampPass, ChampEnable,
// ChampCleSSH, ChampSNMP (absentes si vides). Journalise
// journal.credential_used, sans aucune valeur. Réservé au lancement d'une
// exécution (internal/executions).
func Secrets(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (map[string]string, error) {
	return nil, ErrNonImplemente
}
