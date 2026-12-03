package utilisateurs

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

type vueProfil struct {
	Nom  string
	Cles []Cle
	Ko   bool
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
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Code: code, Titre: "Mon profil", Nav: "profil", Message: message,
		Donnees: vueProfil{Nom: u.Nom, Cles: cles, Ko: ko}})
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
		message = "Ancien mot de passe incorrect"
	case len([]rune(nouveau)) < minMotDePasse:
		message = errCourt.Error()
	case nouveau != r.PostFormValue("confirmation"):
		message = "Les deux mots de passe diffèrent"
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
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "Change son mot de passe", "")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	pageProfil(w, r, d, http.StatusOK, "Mot de passe changé", false)
}
