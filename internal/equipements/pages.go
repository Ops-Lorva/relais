package equipements

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// executionsAffichees : exécutions montrées sur la fiche d'un équipement.
const executionsAffichees = 20

func monterPages(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /equipment", avec(pageParc))
	mux.HandleFunc("GET /equipment/{id}", avec(pageFiche))
	mux.HandleFunc("POST /equipment/{id}/reread", avec(relire))
	mux.HandleFunc("GET /sites/{id}/equipment", avec(pageListe))
	// Ajout à la main : déclare une adresse pour le coffre, session élevée.
	mux.HandleFunc("POST /sites/{id}/equipment", auth.ExigerElevation(d, avec(ajouter)))
	mux.HandleFunc("POST /sites/{id}/equipment/candidates/{candidat}/retire", auth.ExigerElevation(d, avec(retirerCandidat)))
}

// Equipement est un équipement tel que la fiche le montre.
type Equipement struct {
	ID                                      int64
	Serie, Nom, Modele, Version, Plateforme string
	Rommon, Mode, Famille, AdresseGestion   string
	SiteID, BoitierID, VuLe, PremiereVue    sql.NullInt64
	Site, Boitier                           string
}

// lireEquipement lit l'équipement id s'il est visible par u (son site,
// ou aucun site).
func lireEquipement(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (Equipement, bool, error) {
	e := Equipement{ID: id}
	err := d.DB.QueryRowContext(ctx, `SELECT e.serie, IFNULL(e.nom, ''), IFNULL(e.modele, ''), IFNULL(e.version, ''), IFNULL(e.plateforme, ''),
		IFNULL(e.rommon, ''), IFNULL(e.mode, ''), IFNULL(e.famille, ''), IFNULL(e.adresse_gestion, ''), e.site_id, e.boitier_id, e.vu_le, e.premiere_vue,
		IFNULL(s.nom, ''), IFNULL(b.nom, '')
		FROM equipements e LEFT JOIN sites s ON s.id = e.site_id LEFT JOIN boitiers b ON b.id = e.boitier_id
		WHERE e.id = ? AND e.candidat = 0`, id).
		Scan(&e.Serie, &e.Nom, &e.Modele, &e.Version, &e.Plateforme, &e.Rommon, &e.Mode, &e.Famille, &e.AdresseGestion,
			&e.SiteID, &e.BoitierID, &e.VuLe, &e.PremiereVue, &e.Site, &e.Boitier)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	var site *int64
	if e.SiteID.Valid {
		site = &e.SiteID.Int64
	}
	return e, auth.PeutVoirSite(u, site), nil
}

// Connexion est une connexion de l'équipement.
type Connexion struct {
	Type, Port, Adresse, Source, Boitier string
	Declaree                             bool
	VuLe                                 sql.NullInt64
}

// Voisin est un voisin CDP/LLDP lu sur l'équipement.
type Voisin struct {
	Nom, Modele, Adresse, PortLocal, PortDistant, Protocole string
}

type executionVue struct {
	ID, Script, Version, Etat, Site string
	Debut                           sql.NullInt64
}

// fiche est la page d'un équipement.
type fiche struct {
	Equipement
	Connexions                       []Connexion
	Interfaces                       []Interface
	VLANs                            []VLAN
	Voisins                          []Voisin
	InterfacesLu, VLANsLu, VoisinsLu int64
	Executions                       []executionVue
	PeutRelire                       bool // admin ou technicien du site
}

func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherFiche(w, r, d, "", 0)
}

func afficherFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, message string, code int) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		introuvable(w, r)
		return
	}
	e, ok, err := lireEquipement(ctx, d, app.UtilisateurDe(ctx), id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		introuvable(w, r)
		return
	}
	f := fiche{Equipement: e}
	if e.SiteID.Valid {
		f.PeutRelire = PeutRelire(app.UtilisateurDe(ctx), &e.SiteID.Int64)
	} else {
		f.PeutRelire = PeutRelire(app.UtilisateurDe(ctx), nil)
	}
	if err := parcourir(ctx, d, `SELECT c.type, IFNULL(c.port_id, ''), IFNULL(c.adresse, ''), IFNULL(c.source, ''), IFNULL(b.nom, ''), c.declaree, c.vu_le
		FROM equipement_connexions c LEFT JOIN boitiers b ON b.id = c.boitier_id WHERE c.equipement_id = ?
		ORDER BY c.type = 'console' DESC, c.declaree DESC, c.vu_le DESC`, []any{id}, func(rows *sql.Rows) error {
		var c Connexion
		if err := rows.Scan(&c.Type, &c.Port, &c.Adresse, &c.Source, &c.Boitier, &c.Declaree, &c.VuLe); err != nil {
			return err
		}
		f.Connexions = append(f.Connexions, c)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.Interfaces, f.InterfacesLu, err = interfacesLues(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.VLANs, f.VLANsLu, err = vlansLus(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.VoisinsLu, err = derniereLecture(ctx, d, "equipement_voisins", id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT IFNULL(nom, ''), IFNULL(modele, ''), IFNULL(adresse, ''), IFNULL(port_local, ''), IFNULL(port_distant, ''),
		IFNULL(protocole, '') FROM equipement_voisins WHERE equipement_id = ? AND lu_le = ? ORDER BY rowid`, []any{id, f.VoisinsLu}, func(rows *sql.Rows) error {
		var v Voisin
		if err := rows.Scan(&v.Nom, &v.Modele, &v.Adresse, &v.PortLocal, &v.PortDistant, &v.Protocole); err != nil {
			return err
		}
		f.Voisins = append(f.Voisins, v)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT x.execution_id, IFNULL(e.slug, ''), IFNULL(e.version, ''), IFNULL(e.etat, ''), IFNULL(s.nom, ''), e.debut
		FROM equipement_executions x JOIN executions e ON e.id = x.execution_id LEFT JOIN sites s ON s.id = x.site_id
		WHERE x.equipement_id = ? ORDER BY x.lu_le DESC LIMIT ?`, []any{id, executionsAffichees}, func(rows *sql.Rows) error {
		var x executionVue
		if err := rows.Scan(&x.ID, &x.Script, &x.Version, &x.Etat, &x.Site, &x.Debut); err != nil {
			return err
		}
		f.Executions = append(f.Executions, x)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := e.Nom
	if titre == "" {
		titre = e.Serie
	}
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: titre, Nav: "equipements", Donnees: f, Message: message, Code: code})
}

// relire lance, au nom de l'utilisateur (RelirePour : admin ou technicien
// du site), l'inventaire de l'équipement (script de rôle publié vers son
// boîtier) et mène à son suivi.
func relire(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		introuvable(w, r)
		return
	}
	if _, ok, err := lireEquipement(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreurInterne(w, r, err)
		return
	} else if !ok {
		introuvable(w, r)
		return
	}
	exec, err := RelirePour(ctx, d, app.UtilisateurDe(ctx), id, manifeste.RoleInventaire)
	if errors.Is(err, ErrInterdit) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "equipements.error.forbidden"))
		return
	}
	if errors.Is(err, ErrAgentAncien) {
		afficherFiche(w, r, d, i18n.TC(ctx, "equipements.error.agent"), http.StatusConflict)
		return
	}
	if err != nil {
		if !errors.Is(err, ErrIndisponible) {
			log.Printf("equipements: relecture de %d : %v", id, err)
		}
		afficherFiche(w, r, d, i18n.TC(ctx, "equipements.error.reread"), http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/executions/"+exec, http.StatusSeeOther)
}

// Ligne est un équipement de la liste d'un site ou du parc.
type Ligne struct {
	ID                                int64
	Nom, Modele, Version, Serie, Site string
	Connexions                        []string // « console1 », « ssh 192.0.2.2 »
	VuLe                              sql.NullInt64
}

// DuSite rend les équipements lus (non candidats) du site, par nom puis
// série, avec leurs connexions (déclarées d'abord).
func DuSite(ctx context.Context, d *app.Deps, siteID int64) ([]Ligne, error) {
	return lignesOu(ctx, d, `e.site_id = ?`, []any{siteID})
}

// lignesOu rend les équipements lus qui vérifient where (sur equipements
// e), par nom puis série, avec leur site et leurs connexions.
func lignesOu(ctx context.Context, d *app.Deps, where string, args []any) ([]Ligne, error) {
	var l []Ligne
	if err := parcourir(ctx, d, `SELECT e.id, IFNULL(e.nom, ''), IFNULL(e.modele, ''), IFNULL(e.version, ''), e.serie, IFNULL(s.nom, ''), e.vu_le
		FROM equipements e LEFT JOIN sites s ON s.id = e.site_id
		WHERE `+where+` AND e.candidat = 0 ORDER BY e.nom, e.serie`, args, func(rows *sql.Rows) error {
		var x Ligne
		if err := rows.Scan(&x.ID, &x.Nom, &x.Modele, &x.Version, &x.Serie, &x.Site, &x.VuLe); err != nil {
			return err
		}
		l = append(l, x)
		return nil
	}); err != nil {
		return nil, err
	}
	for i := range l {
		if err := parcourir(ctx, d, `SELECT type, IFNULL(port_id, ''), IFNULL(adresse, '') FROM equipement_connexions WHERE equipement_id = ?
			ORDER BY type = 'console' DESC, declaree DESC, vu_le DESC`, []any{l[i].ID}, func(rows *sql.Rows) error {
			var typ, port, a string
			if err := rows.Scan(&typ, &port, &a); err != nil {
				return err
			}
			c := port
			if typ != "console" {
				c = typ + " " + a
			}
			l[i].Connexions = append(l[i].Connexions, c)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// pageParc liste les équipements des sites visibles par l'utilisateur ;
// ?device= : ceux vus en dernier par ce boîtier.
func pageParc(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	where, args := auth.FiltreBoitiers(app.UtilisateurDe(ctx), "e")
	if b, err := strconv.ParseInt(r.URL.Query().Get("device"), 10, 64); err == nil {
		where, args = where+` AND e.boitier_id = ?`, append(args, b)
	}
	l, err := lignesOu(ctx, d, where, args)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "parc", ui.Page{Titre: i18n.TC(ctx, "equipements.fleet.title"), Nav: "equipements", Donnees: l})
}

// liste est la page des équipements d'un site.
type liste struct {
	SiteID       int64
	Site         string
	Equipements  []Ligne
	Candidats    []candidat
	Adresse, Nom string // saisie refusée, rendue au formulaire
	PeutAjouter  bool   // admin ou technicien du site : ajouter, retirer
}

// lireSite rend le nom du site id s'il est visible par u.
func lireSite(r *http.Request, d *app.Deps) (int64, string, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !auth.PeutVoirSite(app.UtilisateurDe(r.Context()), &id) {
		return 0, "", false, nil
	}
	var nom string
	err = d.DB.QueryRowContext(r.Context(), `SELECT nom FROM sites WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return id, nom, err == nil, err
}

func pageListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherListe(w, r, d, liste{}, "", 0)
}

func afficherListe(w http.ResponseWriter, r *http.Request, d *app.Deps, l liste, message string, code int) {
	ctx := r.Context()
	id, nom, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		introuvable(w, r)
		return
	}
	l.SiteID, l.Site = id, nom
	l.PeutAjouter = PeutAjouter(app.UtilisateurDe(ctx), id)
	var boitiers []int64
	if err := parcourir(ctx, d, `SELECT id FROM boitiers WHERE site_id = ? AND revoque_le IS NULL`, []any{id}, func(rows *sql.Rows) error {
		var b int64
		boitiers = append(boitiers, b)
		return rows.Scan(&boitiers[len(boitiers)-1])
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, b := range boitiers {
		if err := synchroniser(ctx, d, b); err != nil {
			log.Printf("equipements: candidats du boîtier %d : %v", b, err)
		}
	}
	if l.Equipements, err = DuSite(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if l.Candidats, err = candidatsDe(ctx, d, sql.NullInt64{Int64: id, Valid: true}, 0, false); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "equipements.list.title", nom), Nav: "equipements", Donnees: l, Message: message, Code: code})
}

// ajouter ajoute un équipement à la main sur le site (admin ou technicien
// du site, session élevée, adresse IPv4 privée, nom libre) : il est
// déclaré pour le coffre.
func ajouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, _, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		introuvable(w, r)
		return
	}
	saisie := liste{Adresse: r.PostFormValue("adresse"), Nom: r.PostFormValue("nom")}
	err = ajouterManuel(ctx, d, app.UtilisateurDe(ctx), id, saisie.Adresse, saisie.Nom)
	switch {
	case errors.Is(err, ErrInterdit):
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "equipements.error.forbidden"))
	case errors.Is(err, ErrAdresse):
		afficherListe(w, r, d, saisie, i18n.TC(ctx, "equipements.error.address"), http.StatusUnprocessableEntity)
	case errors.Is(err, ErrDejaConnue):
		afficherListe(w, r, d, saisie, i18n.TC(ctx, "equipements.error.known"), http.StatusUnprocessableEntity)
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10)+"/equipment", http.StatusSeeOther)
	}
}

// retirerCandidat retire un candidat du site (admin ou technicien du
// site, session élevée).
func retirerCandidat(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, _, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	cid, errID := strconv.ParseInt(r.PathValue("candidat"), 10, 64)
	if !ok || errID != nil {
		introuvable(w, r)
		return
	}
	ok, err = retirer(ctx, d, app.UtilisateurDe(ctx), id, cid)
	if errors.Is(err, ErrInterdit) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "equipements.error.forbidden"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		introuvable(w, r)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10)+"/equipment", http.StatusSeeOther)
}

func introuvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "equipements.error.not_found"))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("equipements: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "equipements.error.internal"))
}
