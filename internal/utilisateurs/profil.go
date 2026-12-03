package utilisateurs

import (
	"net/http"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

type vueProfil struct {
	Nom     string
	Cles    []Cle
	Langues []choixLangue
	Ko      bool
}

// choixLangue est une langue de la liste, nommée dans sa propre langue.
type choixLangue struct {
	Code, Nom string
	Choisie   bool
}

// pageProfil affiche le profil de l'utilisateur connecté, avec un message
// (ko : message d'erreur).
func pageProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	u := app.UtilisateurDe(r.Context())
	cles, err := clesDe(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	courante := i18n.LangueDe(r.Context())
	var langues []choixLangue
	for _, l := range i18n.Langues {
		langues = append(langues, choixLangue{Code: l, Nom: i18n.T(l, "profile.language.name"), Choisie: l == courante})
	}
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "profile.title"), Nav: "profil", Message: message,
		Donnees: vueProfil{Nom: u.Nom, Cles: cles, Langues: langues, Ko: ko}})
}

func changerMotDePasse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ancien, nouveau := r.PostFormValue("ancien"), r.PostFormValue("nouveau")
	var hash string
	if err := d.DB.QueryRowContext(ctx, `SELECT mdp_hash FROM utilisateurs WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		erreurInterne(w, r, err)
		return
	}
	message := ""
	switch {
	case !auth.VerifierMotDePasse(hash, ancien):
		message = i18n.TC(ctx, "profile.password.wrong")
	case len([]rune(nouveau)) < minMotDePasse:
		message = messageErreur(ctx, errCourt)
	case nouveau != r.PostFormValue("confirmation"):
		message = i18n.TC(ctx, "profile.password.mismatch")
	}
	if message != "" {
		pageProfil(w, r, d, http.StatusBadRequest, message, true)
		return
	}
	hash, err := auth.HacherMotDePasse(nouveau)
	if err == nil {
		_, err = d.DB.ExecContext(ctx, `UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, u.ID)
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.password_changed", "")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.password.changed"), false)
}

// changerLangue enregistre la langue de l'utilisateur connecté.
func changerLangue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	langue := r.PostFormValue("langue")
	if !slices.Contains(i18n.Langues, langue) {
		pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.language.unknown"), true)
		return
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET langue = ? WHERE id = ?`, langue, u.ID)
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.language_changed", langue)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}
