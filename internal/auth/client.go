package auth

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// A client account reaches only what is listed here; any other route,
// including one added later, answers 404 to it (Middleware). The pages
// are exact paths, or prefixes when they end with "/".
var (
	// clientCompte: its own security (second factor, password, elevation
	// to remove a factor), preferences and logout.
	clientCompte = []string{"/account/security", "/profile/security", "/profile/security/", "/profile/password",
		"/auth/elevate", "/auth/elevate/", "/account/preferences", "/profile/language", "/logout"}
	// clientDoc: the documentation pages of a granted site, read only,
	// after /sites/{id}; "#" is a numeric segment. {} is /sites/{id} itself,
	// the Overview (internal/sites, voir, scrubs it for a client).
	clientDoc = [][]string{
		{},
		{"networks"}, {"networks", "#"},
		{"equipment"}, {"equipment", "#"}, {"equipment", "#", "image", "*"},
		{"racks"}, {"racks", "#"}, {"racks", "#", "photos", "#"},
		{"topology"},
	}
)

// clientAutorise says whether client u may send method on chemin.
func clientAutorise(u *app.Utilisateur, methode, chemin string) bool {
	if dans(chemin, clientCompte) {
		return true
	}
	if methode != http.MethodGet && methode != http.MethodHead {
		return false
	}
	if chemin == "/sites" {
		return true
	}
	reste, ok := strings.CutPrefix(chemin, "/sites/")
	if !ok {
		return false
	}
	segments := strings.Split(reste, "/")
	id, err := strconv.ParseInt(segments[0], 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != segments[0] || !slices.Contains(u.ClientSites, id) {
		return false
	}
	for _, motif := range clientDoc {
		if correspond(segments[1:], motif) {
			return true
		}
	}
	return false
}

// correspond says whether the path's segments follow the pattern: "#" a
// number, "*" a non-empty name, otherwise the word itself.
func correspond(segments, motif []string) bool {
	if len(segments) != len(motif) {
		return false
	}
	for k, m := range motif {
		s := segments[k]
		switch m {
		case "#":
			if s == "" || strings.Trim(s, "0123456789") != "" {
				return false
			}
		case "*":
			if s == "" || s == "." || s == ".." {
				return false
			}
		default:
			if s != m {
				return false
			}
		}
	}
	return true
}

// AccueilClient is the home page of client u: the Overview of its site if
// it has only one, the list of its sites otherwise.
func AccueilClient(u *app.Utilisateur) string {
	if len(u.ClientSites) == 1 {
		return "/sites/" + strconv.FormatInt(u.ClientSites[0], 10)
	}
	return "/sites"
}

// gardeClient answers for client u outside its allow-list (404, as for
// a page that does not exist) and returns false; true if the request
// may go on.
func gardeClient(w http.ResponseWriter, r *http.Request, u *app.Utilisateur) bool {
	if !u.IsClient() || clientAutorise(u, r.Method, r.URL.Path) {
		return true
	}
	// The landing pages of the others ("/", and /devices where the login
	// leads) send a client home.
	if (r.URL.Path == "/" || r.URL.Path == "/devices") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		http.Redirect(w, r, AccueilClient(u), http.StatusSeeOther)
		return false
	}
	if attendJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"not found"}`))
		return false
	}
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "ui.error.not_found"))
	return false
}

// CanReadSiteDoc says whether u reads the documentation of site siteID:
// whoever sees its boxes, and a client to which it is granted.
func CanReadSiteDoc(u *app.Utilisateur, siteID *int64) bool {
	if u.IsClient() {
		return siteID != nil && slices.Contains(u.ClientSites, *siteID)
	}
	return PeutVoirSite(u, siteID)
}
