package apptest

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// EnLangue returns the request with the language placed in its context,
// as the authentication middleware would.
func EnLangue(r *http.Request, langue string) *http.Request {
	return r.WithContext(i18n.AvecLangue(r.Context(), langue))
}
