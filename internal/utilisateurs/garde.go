package utilisateurs

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// gerer reserves a handler for the accounts that have this package's
// management right.
func gerer(h http.HandlerFunc) http.HandlerFunc { return auth.Droit(h, droits.UtilisateursGerer) }
