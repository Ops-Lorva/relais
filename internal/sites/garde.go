package sites

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// gerer restricts a handler to the accounts that have this package's
// management right.
func gerer(h http.HandlerFunc) http.HandlerFunc { return auth.Droit(h, droits.SitesGerer) }
