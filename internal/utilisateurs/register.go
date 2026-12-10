// Package utilisateurs: users, per-site rights, profile and log.
package utilisateurs

import (
	"embed"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Register mounts the package's routes.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /users", gerer(pageUtilisateursAncienne))
	mux.HandleFunc("GET /settings/users", gerer(func(w http.ResponseWriter, r *http.Request) { pageUtilisateurs(w, r, d) }))
	mux.HandleFunc("GET /settings/users/new", gerer(func(w http.ResponseWriter, r *http.Request) { pageFiche(w, r, d, 0) }))
	mux.HandleFunc("GET /settings/users/{id}", gerer(func(w http.ResponseWriter, r *http.Request) {
		id := idChemin(r)
		if id == 0 {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "users.error.not_found"))
			return
		}
		pageFiche(w, r, d, id)
	}))
	mux.HandleFunc("POST /users", gerer(func(w http.ResponseWriter, r *http.Request) { creer(w, r, d) }))
	mux.HandleFunc("POST /users/{id}", gerer(func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) }))
	mux.HandleFunc("POST /users/{id}/disable", gerer(func(w http.ResponseWriter, r *http.Request) { desactiver(w, r, d) }))
	mux.HandleFunc("POST /users/{id}/enable", gerer(func(w http.ResponseWriter, r *http.Request) { reactiver(w, r, d) }))
	mux.HandleFunc("POST /users/{id}/invite", gerer(func(w http.ResponseWriter, r *http.Request) { renvoyer(w, r, d) }))
	mux.HandleFunc("POST /users/{id}/reset-2fa", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { reinitialiserDeuxFA(w, r, d) })))
	mux.HandleFunc("GET /invite/{jeton}", func(w http.ResponseWriter, r *http.Request) { servirInvitation(w, r, d) })
	mux.HandleFunc("POST /invite/{jeton}", func(w http.ResponseWriter, r *http.Request) { servirInvitation(w, r, d) })
	mux.HandleFunc("GET /profile", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/account/field", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /account/field", func(w http.ResponseWriter, r *http.Request) { pageProfil(w, r, d, http.StatusOK, "", false) })
	mux.HandleFunc("GET /account/preferences", func(w http.ResponseWriter, r *http.Request) { pagePreferences(w, r, d, http.StatusOK, "", false) })
	mux.HandleFunc("POST /profile/keys", func(w http.ResponseWriter, r *http.Request) { ajouterCle(w, r, d) })
	mux.HandleFunc("POST /profile/keys/{id}/remove", func(w http.ResponseWriter, r *http.Request) { retirerCle(w, r, d) })
	mux.HandleFunc("POST /profile/language", func(w http.ResponseWriter, r *http.Request) { changerLangue(w, r, d) })
	mux.HandleFunc("POST /profile/password", func(w http.ResponseWriter, r *http.Request) { changerMotDePasse(w, r, d) })
	mux.HandleFunc("POST /profile/pin", func(w http.ResponseWriter, r *http.Request) { tirerPIN(w, r, d) })
	mux.HandleFunc("POST /profile/pin/choose", func(w http.ResponseWriter, r *http.Request) { choisirPIN(w, r, d) })
	mux.HandleFunc("POST /profile/identifier", func(w http.ResponseWriter, r *http.Request) { changerIdentifiant(w, r, d) })
	mux.HandleFunc("GET /profile/ssh-config", func(w http.ResponseWriter, r *http.Request) { telechargerConfig(w, r, d) })
	mux.HandleFunc("POST /profile/ssh-config/token", func(w http.ResponseWriter, r *http.Request) { creerJetonConfig(w, r, d) })
	mux.HandleFunc("POST /profile/ssh-config/token/revoke", func(w http.ResponseWriter, r *http.Request) { revoquerJetonConfig(w, r, d) })
	mux.HandleFunc("POST /profile/api-keys", auth.Droit(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { creerCleAPI(w, r, d) }), droits.APICles))
	mux.HandleFunc("POST /profile/api-keys/{id}/revoke", auth.Droit(func(w http.ResponseWriter, r *http.Request) { revoquerCleAPI(w, r, d) }, droits.APICles))
	mux.HandleFunc("POST /profile/api-keys/{id}/go", auth.Droit(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { activerGo(w, r, d) }), droits.APICles))
	mux.HandleFunc("POST /profile/api-keys/{id}/go/off", auth.Droit(func(w http.ResponseWriter, r *http.Request) { couperGo(w, r, d) }, droits.APICles))
	lectures := &limiteurLectures{}
	mux.HandleFunc("GET /ssh-config", func(w http.ResponseWriter, r *http.Request) { lireParJeton(w, r, d, lectures) })
	monterGroupesDroits(mux, d)
	mux.HandleFunc("GET /audit", auth.Droit(func(w http.ResponseWriter, r *http.Request) { pageJournal(w, r, d) }, droits.JournalVoir))
}

// idChemin reads identifier {id} from the path; 0 if it is invalid.
func idChemin(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("utilisateurs: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
