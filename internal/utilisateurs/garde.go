package utilisateurs

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// gerer réserve un gestionnaire aux comptes qui ont le droit de gestion
// de ce paquet.
func gerer(h http.HandlerFunc) http.HandlerFunc { return auth.Droit(h, droits.UtilisateursGerer) }
