package boitiers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// fiche est la donnée du gabarit fiche.
type fiche struct {
	boitier
	Onglet      string // port_id, "network" ou "equipment"
	Port        *port  // port de l'onglet courant, nil hors console
	Equipements []equipementVu
	Sites       []site // admin seulement, pour Déplacer
	PeutAgir    bool   // préparer une opération : admin ou technicien du site
	Etat        profils.EtatProfil
	Wifi        reglages.WifiGestion
	ViaTunnel   bool // en ligne par le tunnel ; faux en secours HTTPS
	Confiance   publication.EtatConfiance
	// IsolementReseau : pourquoi le tunnel n'est pas fermé aux scripts,
	// annoncé par l'agent en ligne ; "" s'il l'est.
	IsolementReseau string
}

type equipementVu struct {
	Nom, Modele, Version, Serie, Source string
	Connexions                          []string
}

type site struct {
	ID  int64
	Nom string
}

// Barre rend « C9200L-24P · FOC2741X0AB · IOS XE 17.9.4 · 9600 bauds »,
// dans la langue donnée.
func (p port) Barre(langue string) string {
	var parts []string
	for _, s := range []string{p.Equipement.Modele, p.Serie, p.Equipement.Version} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if p.Vitesse > 0 {
		parts = append(parts, i18n.T(langue, "devices.port.baud", p.Vitesse))
	}
	return strings.Join(parts, " · ")
}

// Titre rend « Relais-04 · Clinique Nord » ou « Relais-04 ».
func (b boitier) Titre() string {
	if b.Site == "" {
		return b.Nom
	}
	return b.Nom + " · " + b.Site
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

func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "devices.error.not_found"))
		return
	}
	f := fiche{boitier: b, Onglet: r.URL.Query().Get("tab"), PeutAgir: auth.PeutAgir(app.UtilisateurDe(r.Context()), b.SiteID)}
	for i := range b.Ports {
		if b.Ports[i].ID == f.Onglet {
			f.Port = &b.Ports[i]
		}
	}
	if f.Port == nil && f.Onglet != "network" && f.Onglet != "equipment" {
		f.Onglet = "network"
		if len(b.Ports) > 0 {
			f.Port, f.Onglet = &b.Ports[0], b.Ports[0].ID
		}
	}
	f.ViaTunnel = d.Agents.ViaTunnel(b.ID)
	ctx := r.Context()
	if f.Etat, err = profils.LireEtat(ctx, d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.Wifi, err = reglages.WifiBoitier(ctx, d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.IsolementReseau = publication.IsolementReseau(d, b.ID)
	if f.Confiance, err = publication.Confiance(ctx, d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.Onglet == "equipment" {
		rows, err := d.DB.QueryContext(ctx, `SELECT IFNULL(nom, ''), IFNULL(modele, ''), IFNULL(version, ''), serie, IFNULL(source, ''), IFNULL(connexions_json, '')
			FROM equipements WHERE boitier_id = ? ORDER BY nom, serie`, b.ID)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var e equipementVu
			var cx string
			if err := rows.Scan(&e.Nom, &e.Modele, &e.Version, &e.Serie, &e.Source, &cx); err != nil {
				erreurInterne(w, r, err)
				return
			}
			json.Unmarshal([]byte(cx), &e.Connexions) // illisible = aucune connexion affichée
			f.Equipements = append(f.Equipements, e)
		}
		if err := rows.Err(); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if app.UtilisateurDe(ctx).EstAdmin() {
		if f.Sites, err = listerSites(r, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: b.Nom, Nav: "boitiers", Donnees: f})
}

func listerSites(r *http.Request, d *app.Deps) ([]site, error) {
	rows, err := d.DB.QueryContext(r.Context(), `SELECT id, nom FROM sites ORDER BY nom`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ss []site
	for rows.Next() {
		var s site
		if err := rows.Scan(&s.ID, &s.Nom); err != nil {
			return nil, err
		}
		ss = append(ss, s)
	}
	return ss, rows.Err()
}

// lireSite rend le site choisi dans le champ site_id : "" = sans site.
// ok est faux si le site n'existe pas.
func lireSite(r *http.Request, d *app.Deps) (id *int64, nom string, ok bool, err error) {
	v := r.PostFormValue("site_id")
	if v == "" {
		return nil, "", true, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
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
	if (siteID == nil && b.SiteID == nil) || (siteID != nil && b.SiteID != nil && *siteID == *b.SiteID) {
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
	action := "devices.audit.moved"
	if siteID == nil {
		action = "devices.audit.unassigned"
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &b.ID, action, nomSite); err != nil {
		log.Printf("boitiers: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{
		Type: evenements.BoitierDeplace, Quand: time.Unix(maintenant, 0), BoitierID: &b.ID,
		ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"nom": b.Nom, "site": nomSite},
	})
	http.Redirect(w, r, retour, http.StatusSeeOther)
}

// Terminal dit si l'onglet courant affiche la console du port.
func (f fiche) Terminal() bool {
	return f.Port != nil && f.Port.Adaptateur && f.EnLigne
}

// SiteCourant rend l'identifiant du site du boîtier, 0 sans site.
func (b boitier) SiteCourant() int64 {
	if b.SiteID == nil {
		return 0
	}
	return *b.SiteID
}
