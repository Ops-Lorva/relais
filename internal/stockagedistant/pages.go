package stockagedistant

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vueStockage est la donnée de la page du stockage d'un équipement.
type vueStockage struct {
	ID        int64
	Nom       string
	Lecture   Lecture
	EnService []Fichier
	Inactifs  []ligneInactif
	Autres    []Fichier
	PeutAgir  bool // relire et supprimer : admin ou technicien du site
}

// ligneInactif : un fichier inactif, et s'il peut être coché.
type ligneInactif struct {
	Fichier
	Supprimable bool
}

func idChemin(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "storage.error.not_found"))
		return 0, false
	}
	return id, true
}

func page(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	afficher(w, r, d, id, http.StatusOK, "")
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	e, err := visible(ctx, d, u, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueStockage{ID: e.ID, Nom: e.Nom, PeutAgir: peutAgir(u, e.siteID)}
	if v.Lecture, err = Lire(ctx, d, id); err != nil {
		erreur(w, r, err)
		return
	}
	for _, f := range v.Lecture.Fichiers {
		switch f.Etat {
		case EtatEnService:
			v.EnService = append(v.EnService, f)
		case EtatInactif:
			v.Inactifs = append(v.Inactifs, ligneInactif{f, supprimable(f)})
		default:
			v.Autres = append(v.Autres, f)
		}
	}
	ui.Afficher(w, r, gabarits, "stockage", ui.Page{Code: code, Titre: e.Nom, Nav: "equipements", Donnees: v, Message: message})
}

func relire(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	exec, err := RelirePour(ctx, d, app.UtilisateurDe(ctx), id)
	if err != nil {
		echec(w, r, d, id, err)
		return
	}
	http.Redirect(w, r, "/executions/"+exec, http.StatusSeeOther)
}

func supprimer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(r.Context(), "storage.error.form"))
		return
	}
	ctx := r.Context()
	exec, err := Supprimer(ctx, d, app.UtilisateurDe(ctx), id, r.PostForm["fichier"], r.PostFormValue("accord") == "1")
	if err != nil {
		echec(w, r, d, id, err)
		return
	}
	http.Redirect(w, r, "/executions/"+exec, http.StatusSeeOther)
}

// echec réaffiche la page avec le message d'un refus, ou rend l'erreur.
func echec(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, err error) {
	cle := ""
	switch {
	case errors.Is(err, ErrSansAccord):
		cle = "storage.error.consent"
	case errors.Is(err, ErrAucunFichier):
		cle = "storage.error.none"
	case errors.Is(err, ErrNonInactif):
		cle = "storage.error.not_inactive"
	case errors.Is(err, ErrIndisponible):
		cle = "storage.error.unreachable"
	case errors.Is(err, ErrSansConsole):
		cle = "storage.error.no_console"
	case errors.Is(err, ErrOccupe):
		cle = "storage.error.busy"
	case errors.Is(err, ErrAgentAncien):
		cle = "storage.error.agent_outdated"
	case errors.Is(err, executions.ErrAucunScript):
		cle = "storage.error.no_script"
	case errors.Is(err, executions.ErrHorsLigne):
		cle = "storage.error.offline"
	case errors.Is(err, executions.ErrAgentAncien), errors.Is(err, executions.ErrNonPublie):
		cle = "storage.error.agent"
	default:
		erreur(w, r, err)
		return
	}
	afficher(w, r, d, id, http.StatusConflict, i18n.TC(r.Context(), cle))
}

func erreur(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "storage.error.not_found"))
		return
	}
	if errors.Is(err, ErrInterdit) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
		return
	}
	log.Printf("stockagedistant: %v", err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
