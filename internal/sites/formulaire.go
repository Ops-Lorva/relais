package sites

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/groupes"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/selecteur"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// champGroupes préfixe les champs du sélecteur de groupes du formulaire.
const champGroupes = "groupes"

// formulaire est la donnée du gabarit formulaire : ID nul pour un nouveau
// site ; Groupes, le sélecteur des groupes du site ; ParDefaut : le site
// par défaut, sans groupes (il est ouvert à tous les techniciens).
type formulaire struct {
	ID     int64
	Ancien string // nom enregistré, pour le titre
	Site
	Groupes   selecteur.Selecteur
	ParDefaut bool
}

// parDefaut dit si le site id est le site par défaut.
func parDefaut(ctx context.Context, d *app.Deps, id int64) (bool, error) {
	var p bool
	err := d.DB.QueryRowContext(ctx, `SELECT par_defaut FROM sites WHERE id = ?`, id).Scan(&p)
	return p, err
}

// groupesDuSite rend les groupes en cours du site (0 : aucun).
func groupesDuSite(ctx context.Context, d *app.Deps, id int64) ([]int64, error) {
	if id == 0 {
		return nil, nil
	}
	l, err := groupes.GroupesDeSite(ctx, d, id)
	ids := make([]int64, len(l))
	for i, g := range l {
		ids[i] = g.ID
	}
	return ids, err
}

// afficherFormulaire rend le formulaire f avec la sélection sel, la
// recherche q ouverte si ouvrir, le code et le message donnés.
func afficherFormulaire(w http.ResponseWriter, r *http.Request, d *app.Deps, f formulaire, sel selecteur.Selection, q string, ouvrir bool, code int, message string) {
	ctx := r.Context()
	var err error
	if f.Groupes, err = selecteur.Construire(ctx, d, champGroupes, "g", sel); err == nil && ouvrir {
		err = f.Groupes.Ouvrir(ctx, d, q)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := i18n.TC(ctx, "sites.new.title")
	if f.ID != 0 {
		titre = i18n.TC(ctx, "sites.edit.title", f.Ancien)
	}
	ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: titre, Nav: "sites", Donnees: f, Message: message, Code: code})
}

func pageNouveau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherFormulaire(w, r, d, formulaire{}, selecteur.Selection{}, "", false, 0, "")
}

func pageModifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, s, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
		return
	}
	g, err := groupesDuSite(r.Context(), d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defaut, err := parDefaut(r.Context(), d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	afficherFormulaire(w, r, d, formulaire{ID: id, Ancien: s.Nom, Site: s, ParDefaut: defaut}, selecteur.Selection{Groupes: g}, "", false, 0, "")
}

// actionSelecteur traite une action du sélecteur (sans JS) : la page se
// réaffiche avec la saisie, rien n'est enregistré. Rend faux s'il n'y en
// a pas.
func actionSelecteur(w http.ResponseWriter, r *http.Request, d *app.Deps, f formulaire) (selecteur.Selection, bool) {
	sel, action, q := selecteur.Lire(r, champGroupes)
	if action == "" {
		return sel, false
	}
	sel, err := selecteur.Appliquer(r.Context(), d, sel, action)
	if err != nil {
		erreurInterne(w, r, err)
		return sel, true
	}
	afficherFormulaire(w, r, d, f, sel, q, action == "?", 0, "")
	return sel, true
}

func creer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	f := formulaire{Site: lireFormulaire(r)}
	sel, fait := actionSelecteur(w, r, d, f)
	if fait {
		return
	}
	id, err := Creer(r.Context(), d, f.Site)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) {
		afficherFormulaire(w, r, d, f, sel, "", false, http.StatusOK, messageErreur(r.Context(), err))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ecrireJournal(r, d, "sites.audit.created", strings.TrimSpace(f.Nom))
	if err := appliquerGroupes(r.Context(), d, app.UtilisateurDe(r.Context()), id, sel.Groupes); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func enregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ancien, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
		return
	}
	f := formulaire{ID: id, Ancien: ancien.Nom, Site: lireFormulaire(r)}
	if f.ParDefaut, err = parDefaut(r.Context(), d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	sel, fait := actionSelecteur(w, r, d, f)
	if fait {
		return
	}
	err = modifier(r.Context(), d, id, f.Site)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) {
		afficherFormulaire(w, r, d, f, sel, "", false, http.StatusOK, messageErreur(r.Context(), err))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ecrireJournal(r, d, "sites.audit.updated", strings.TrimSpace(f.Nom))
	if f.ParDefaut {
		http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	if err := appliquerGroupes(r.Context(), d, app.UtilisateurDe(r.Context()), id, sel.Groupes); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// appliquerGroupes met le site dans les groupes voulus et le sort des
// autres (groupes en cours seulement) ; chaque changement est journalisé
// par le paquet groupes, et un retrait ferme les accès qu'il retire.
func appliquerGroupes(ctx context.Context, d *app.Deps, u *app.Utilisateur, site int64, voulus []int64) error {
	actuels, err := groupesDuSite(ctx, d, site)
	if err != nil {
		return err
	}
	for _, g := range voulus {
		if slices.Contains(actuels, g) {
			continue
		}
		if err := groupes.AjouterSites(ctx, d, u, g, []int64{site}); err != nil && !errors.Is(err, groupes.ErrIntrouvable) {
			return err
		}
	}
	for _, g := range actuels {
		if !slices.Contains(voulus, g) {
			if err := groupes.RetirerSite(ctx, d, u, g, site); err != nil && !errors.Is(err, groupes.ErrIntrouvable) {
				return err
			}
		}
	}
	return nil
}
