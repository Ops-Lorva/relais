package boitiers

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// apercu est la donnée du gabarit fiche (onglet Aperçu).
type apercu struct {
	Tete       fiche.TeteBoitier
	Connexions []connexion
	// Manque liste ce qui manque pour partir chez le client (clés de
	// catalogue) ; vide : prêt à partir. Prevu : profil prévu à l'arrivée.
	Manque      []string
	Prevu       string
	Admin       bool   // droit boitiers.gerer
	Adresses    bool   // droit adresses.gerer
	Declarer    bool   // adresses.gerer ou ssh.libre : déclarer une adresse SSH
	Sites       []site // admin seulement, pour Déplacer
	SiteCourant int64
	Wifi        reglages.WifiGestion
	// Saisie : formulaire d'ajout d'une adresse SSH refusé (adresse, port).
	Saisie map[string]string
}

// Pret dit si le boîtier est prêt à partir.
func (a apercu) Pret() bool { return len(a.Manque) == 0 }

// Manquant dit si le point quoi (tunnel, site, profile, planned,
// settings) manque pour partir.
func (a apercu) Manquant(quoi string) bool {
	return slices.Contains(a.Manque, "profiles.ready.missing."+quoi)
}

type site struct {
	ID        int64
	Nom       string
	ParDefaut bool
}

// boitierVisible lit le boîtier {id} de la requête s'il est visible.
func boitierVisible(r *http.Request, d *app.Deps) (boitier, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return boitier{}, false, nil
	}
	bs, err := lister(r.Context(), d, app.UtilisateurDe(r.Context()), &id)
	if err != nil || len(bs) == 0 {
		return boitier{}, false, err
	}
	return bs[0], true, nil
}

// ancienOnglet est un onglet console de la 0.6 (?tab=console1).
var ancienOnglet = regexp.MustCompile(`^console[0-9]{1,3}$`)

func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	base := "/devices/" + strconv.FormatInt(id, 10)
	if r.URL.Query().Has("tab") {
		// Onglets de la 0.6 : console, réseau ; tout autre, dont l'ancien
		// onglet des équipements, mène à l'Aperçu.
		cible := base
		switch tab := r.URL.Query().Get("tab"); {
		case tab == "network":
			cible = base + "/network"
		case ancienOnglet.MatchString(tab):
			cible = base + "/terminal?c=" + tab
		}
		if _, err := fiche.Boitier(ctx, d, u, id); errors.Is(err, fiche.ErrIntrouvable) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
			return
		} else if err != nil {
			erreurInterne(w, r, err)
			return
		}
		http.Redirect(w, r, cible, http.StatusMovedPermanently)
		return
	}
	afficherFiche(w, r, d, id, http.StatusOK, "", nil)
}

// afficherFiche affiche l'Aperçu du boîtier id ; message (erreur) et
// saisie (formulaire d'ajout d'une adresse SSH refusé : adresse, port)
// sont réaffichés.
func afficherFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string, saisie map[string]string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	t, err := fiche.Boitier(ctx, d, u, id)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t.Onglet = "apercu"
	if iso := publication.IsolementReseau(d, t.ID); iso != "" {
		t.Alertes = append(t.Alertes, fiche.Alerte{Libelle: i18n.TC(ctx, "publication.network_isolation"), Detail: iso})
	}
	a := apercu{Tete: t, Admin: u.Peut(droits.BoitiersGerer), Adresses: u.Peut(droits.AdressesGerer), Declarer: u.PeutUn(droits.AdressesGerer, droits.SSHLibre)}
	if t.SiteID != nil {
		a.SiteCourant = *t.SiteID
	}
	if a.Connexions, err = lireConnexions(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if a.Manque, err = profils.PretAPartir(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(profil_prevu, '') FROM boitiers WHERE id = ?`, t.ID).Scan(&a.Prevu); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if a.Wifi, err = reglages.WifiBoitier(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if a.Admin {
		if a.Sites, err = listerSites(r, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	a.Saisie = saisie
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: t.Nom, Nav: "boitiers", Donnees: a, Code: code, Message: message})
}

func listerSites(r *http.Request, d *app.Deps) ([]site, error) {
	rows, err := d.DB.QueryContext(r.Context(), `SELECT id, nom, par_defaut FROM sites ORDER BY nom`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ss []site
	for rows.Next() {
		var s site
		if err := rows.Scan(&s.ID, &s.Nom, &s.ParDefaut); err != nil {
			return nil, err
		}
		ss = append(ss, s)
	}
	return ss, rows.Err()
}

// lireSite rend le site choisi dans le champ site_id ; ok est faux si le
// site n'existe pas (ou n'est pas choisi : plus de boîtier sans site).
func lireSite(r *http.Request, d *app.Deps) (id *int64, nom string, ok bool, err error) {
	n, err := strconv.ParseInt(r.PostFormValue("site_id"), 10, 64)
	if err != nil {
		return nil, "", false, nil
	}
	err = d.DB.QueryRowContext(r.Context(), `SELECT nom FROM sites WHERE id = ?`, n).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	return &n, nom, true, nil
}

// deplacer change le site d'un boîtier et tient l'historique boitier_sites.
func deplacer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "devices.error.not_found"))
		return
	}
	siteID, nomSite, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusBadRequest, messageErreur(r.Context(), ErrSiteInconnu))
		return
	}
	retour := "/devices/" + strconv.FormatInt(b.ID, 10)
	if b.SiteID != nil && *siteID == *b.SiteID {
		http.Redirect(w, r, retour, http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE boitiers SET site_id = ? WHERE id = ?`, []any{siteID, b.ID}},
		{`UPDATE boitier_sites SET au = ? WHERE boitier_id = ? AND au IS NULL`, []any{maintenant, b.ID}},
		{`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (?, ?, ?)`, []any{b.ID, siteID, maintenant}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &b.ID, "devices.audit.moved", nomSite); err != nil {
		log.Printf("boitiers: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{
		Type: evenements.BoitierDeplace, Quand: time.Unix(maintenant, 0), BoitierID: &b.ID,
		ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"nom": b.Nom, "site": nomSite},
	})
	http.Redirect(w, r, retour, http.StatusSeeOther)
}
