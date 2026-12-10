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

// champGroupes prefixes the fields of the form's group selector.
const champGroupes = "groupes"

// formulaire is the data of the formulaire template: zero ID for a new
// site; Groupes, the selector of the site's groups; ParDefaut: the
// default site, without groups (it is open to all technicians).
type formulaire struct {
	ID     int64
	Ancien string // saved name, for the title
	Site
	Groupes   selecteur.Selecteur
	ParDefaut bool
}

// parDefaut says whether site id is the default site.
func parDefaut(ctx context.Context, d *app.Deps, id int64) (bool, error) {
	var p bool
	err := d.DB.QueryRowContext(ctx, `SELECT par_defaut FROM sites WHERE id = ?`, id).Scan(&p)
	return p, err
}

// groupesDuSite returns the site's current groups (0: none).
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

// afficherFormulaire returns form f with selection sel, search q open if
// ouvrir, and the given code and message.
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

// actionSelecteur handles a selector action (without JS): the page is
// displayed again with the input, nothing is saved. Returns false if
// there is none.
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

// appliquerGroupes puts the site into the wanted groups and takes it out
// of the others (current groups only); each change is logged by the
// groupes package, and a removal closes the accesses it removes.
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
