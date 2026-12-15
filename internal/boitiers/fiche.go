package boitiers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// apercu is the data of the fiche template (Overview tab).
type apercu struct {
	Tete       fiche.TeteBoitier
	Connexions []connexion
	// Manque lists what is missing to go to the client (catalog keys); empty:
	// ready to go. Prevu: profile planned on arrival.
	Manque      []string
	Prevu       string
	Admin       bool   // boitiers.gerer right
	Adresses    bool   // adresses.gerer right
	Declarer    bool   // adresses.gerer or ssh.declare: declare an SSH or telnet address
	Sites       []site // admin only, for Move
	SiteCourant int64
	Wifi        reglages.WifiGestion
	// Saisie: refused address add form (address, port; type "telnet" for
	// the telnet form).
	Saisie map[string]string
	// Platforms and Credentials offered for the AI access of a declared
	// address (Declarer only).
	Platforms   []string
	Credentials []formulaire.Option
}

// accessFields are the fields of an AI access form: the platform and
// credential selected.
type accessFields struct {
	Platforms   []string
	Credentials []formulaire.Option
	Platform    string
	Credential  string
}

// Acces returns the fields of an AI access form with platform and
// credential (0: none) selected.
func (a apercu) Acces(platform string, credential int64) accessFields {
	f := accessFields{Platforms: a.Platforms, Credentials: a.Credentials, Platform: platform}
	if credential > 0 {
		f.Credential = strconv.FormatInt(credential, 10)
	}
	return f
}

// suggestPlatforms pre-selects, for each declared address without a
// platform, the one deduced from the site's equipment at that address.
func suggestPlatforms(ctx context.Context, d *app.Deps, site *int64, cs []connexion) error {
	if site == nil {
		return nil
	}
	l, err := docsite.Equipements(ctx, d, *site)
	if err != nil {
		return err
	}
	for i := range cs {
		if cs[i].Type == "console" || cs[i].Platform != "" {
			continue
		}
		for _, e := range l {
			if strings.TrimSpace(e.Adresse) == cs[i].Adresse {
				if p := cliguard.DetectPlatform(e.Marque, e.Modele, e.Type); p != cliguard.Unknown {
					cs[i].Suggested = string(p)
				}
				break
			}
		}
	}
	return nil
}

// Pret says whether the box is ready to go.
func (a apercu) Pret() bool { return len(a.Manque) == 0 }

// Manquant says whether item quoi (tunnel, site, profile, planned,
// settings) is missing to go.
func (a apercu) Manquant(quoi string) bool {
	return slices.Contains(a.Manque, "profiles.ready.missing."+quoi)
}

type site struct {
	ID        int64
	Nom       string
	ParDefaut bool
}

// boitierVisible reads the request's box {id} if it is visible.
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

// ancienOnglet is a 0.6 console tab (?tab=console1).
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
		// 0.6 tabs: console, network; any other, including the old devices tab,
		// leads to the Overview.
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

// afficherFiche displays the Overview of box id; message (error) and
// saisie (refused SSH address add form: address, port) are redisplayed.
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
	a := apercu{Tete: t, Admin: u.Peut(droits.BoitiersGerer), Adresses: u.Peut(droits.AdressesGerer), Declarer: u.PeutUn(droits.AdressesGerer, droits.SSHDeclare)}
	if t.SiteID != nil {
		a.SiteCourant = *t.SiteID
	}
	if a.Connexions, err = lireConnexions(ctx, d, u, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if a.Declarer {
		for _, p := range connexions.Platforms {
			a.Platforms = append(a.Platforms, string(p))
		}
		a.Credentials, _ = identifiants.Choisir(ctx, d, u, t.ID, "")
		if err := suggestPlatforms(ctx, d, t.SiteID, a.Connexions); err != nil {
			erreurInterne(w, r, err)
			return
		}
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

// lireSite returns the site chosen in the site_id field; ok is false if
// the site does not exist (or is not chosen: no more boxes without a
// site).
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

// deplacer changes a box's site and keeps the boitier_sites history.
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
