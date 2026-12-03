package apptest

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// EnLangue rend la requête avec la langue placée dans son contexte, comme
// le ferait le middleware d'authentification.
func EnLangue(r *http.Request, langue string) *http.Request {
	return r.WithContext(i18n.AvecLangue(r.Context(), langue))
}
