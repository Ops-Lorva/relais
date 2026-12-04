package sites

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Site est ce que l'on saisit pour un site.
type Site struct {
	Nom, Adresse, Contact, Notes string
}

var (
	// ErrNomPris : un autre site porte déjà ce nom.
	ErrNomPris = errors.New("sites: nom déjà pris")
	// ErrNomVide : le nom est obligatoire.
	ErrNomVide = errors.New("sites: nom obligatoire")
)

// messageErreur rend le texte affiché pour ErrNomPris ou ErrNomVide, dans
// la langue de ctx.
func messageErreur(ctx context.Context, err error) string {
	if errors.Is(err, ErrNomPris) {
		return i18n.TC(ctx, "sites.error.name_taken")
	}
	return i18n.TC(ctx, "sites.error.name_required")
}

func (s *Site) nettoyer() error {
	s.Nom = strings.TrimSpace(s.Nom)
	s.Adresse = strings.TrimSpace(s.Adresse)
	s.Contact = strings.TrimSpace(s.Contact)
	s.Notes = strings.TrimSpace(s.Notes)
	if s.Nom == "" {
		return ErrNomVide
	}
	return nil
}

// Creer enregistre un site et rend son identifiant.
func Creer(ctx context.Context, d *app.Deps, s Site) (int64, error) {
	if err := s.nettoyer(); err != nil {
		return 0, err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO sites (nom, adresse, contact, notes, cree_le) VALUES (?, ?, ?, ?, ?)`,
		s.Nom, s.Adresse, s.Contact, s.Notes, time.Now().Unix())
	if err != nil {
		return 0, contrainte(err)
	}
	return res.LastInsertId()
}

func modifier(ctx context.Context, d *app.Deps, id int64, s Site) error {
	if err := s.nettoyer(); err != nil {
		return err
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE sites SET nom = ?, adresse = ?, contact = ?, notes = ? WHERE id = ?`,
		s.Nom, s.Adresse, s.Contact, s.Notes, id)
	return contrainte(err)
}

func contrainte(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrNomPris
	}
	return err
}

func lireFormulaire(r *http.Request) Site {
	return Site{Nom: r.PostFormValue("nom"), Adresse: r.PostFormValue("adresse"),
		Contact: r.PostFormValue("contact"), Notes: r.PostFormValue("notes")}
}

// ligneListe est une ligne de la liste des sites.
type ligneListe struct {
	ID       int64
	Nom      string
	Adresse  string
	Boitiers int
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	filtre, args := filtreSites(u)
	rows, err := d.DB.QueryContext(r.Context(), `SELECT s.id, s.nom, IFNULL(s.adresse, ''),
		(SELECT COUNT(*) FROM boitiers b WHERE b.site_id = s.id AND b.revoque_le IS NULL)
		FROM sites s WHERE `+filtre+` ORDER BY s.nom`, args...)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	var lignes []ligneListe
	for rows.Next() {
		var l ligneListe
		if err := rows.Scan(&l.ID, &l.Nom, &l.Adresse, &l.Boitiers); err != nil {
			erreurInterne(w, r, err)
			return
		}
		lignes = append(lignes, l)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(r.Context(), "sites.list.title"), Nav: "sites", Donnees: lignes})
}

// filtreSites restreint une requête sur sites (alias s) aux sites visibles.
func filtreSites(u *app.Utilisateur) (string, []any) {
	switch {
	case u == nil:
		return "1=0", nil
	case u.EstAdmin() || u.TousSites:
		return "1=1", nil
	case len(u.Sites) == 0:
		return "1=0", nil
	}
	args := make([]any, len(u.Sites))
	for i, s := range u.Sites {
		args[i] = s
	}
	return "s.id IN (?" + strings.Repeat(", ?", len(u.Sites)-1) + ")", args
}

// fiche est la page d'un site.
type fiche struct {
	ID int64
	Site
	Boitiers    []boitierSite
	Equipements []equipement
	Historique  []passage
	Modeles     []profils.Ligne      // modèles de profils réseau du site
	Fichiers    bibliotheque.Contenu // premier niveau de l'arbre de fichiers du site
}

type boitierSite struct {
	ID      int64
	Nom     string
	Depuis  sql.NullInt64
	EnLigne bool
}

type equipement struct{ Nom, Modele, Version string }

type passage struct {
	Nom    string
	Du, Au sql.NullInt64
}

// lireSite rend le site id s'il est visible par l'utilisateur de la requête.
func lireSite(r *http.Request, d *app.Deps) (int64, Site, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !auth.PeutVoirSite(app.UtilisateurDe(r.Context()), &id) {
		return 0, Site{}, false, nil
	}
	var s Site
	err = d.DB.QueryRowContext(r.Context(), `SELECT nom, IFNULL(adresse, ''), IFNULL(contact, ''), IFNULL(notes, '') FROM sites WHERE id = ?`, id).
		Scan(&s.Nom, &s.Adresse, &s.Contact, &s.Notes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, Site{}, false, nil
	}
	return id, s, err == nil, err
}

func voir(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, s, ok, err := lireSite(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
		return
	}
	f := fiche{ID: id, Site: s}
	ctx := r.Context()
	if err := parcourir(ctx, d, `SELECT b.id, b.nom, (SELECT MAX(du) FROM boitier_sites h WHERE h.boitier_id = b.id AND h.site_id = b.site_id AND h.au IS NULL)
		FROM boitiers b WHERE b.site_id = ? AND b.revoque_le IS NULL ORDER BY b.nom`, []any{id}, func(rows *sql.Rows) error {
		var b boitierSite
		if err := rows.Scan(&b.ID, &b.Nom, &b.Depuis); err != nil {
			return err
		}
		b.EnLigne = d.Agents.EnLigne(b.ID)
		f.Boitiers = append(f.Boitiers, b)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT IFNULL(nom, ''), IFNULL(modele, ''), IFNULL(version, '') FROM equipements WHERE site_id = ? ORDER BY nom, serie`,
		[]any{id}, func(rows *sql.Rows) error {
			var e equipement
			if err := rows.Scan(&e.Nom, &e.Modele, &e.Version); err != nil {
				return err
			}
			f.Equipements = append(f.Equipements, e)
			return nil
		}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT b.nom, h.du, h.au FROM boitier_sites h JOIN boitiers b ON b.id = h.boitier_id
		WHERE h.site_id = ? ORDER BY h.du DESC`, []any{id}, func(rows *sql.Rows) error {
		var p passage
		if err := rows.Scan(&p.Nom, &p.Du, &p.Au); err != nil {
			return err
		}
		f.Historique = append(f.Historique, p)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.Modeles, err = profils.ModelesDuSite(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if f.Fichiers, err = bibliotheque.ContenuSite(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: s.Nom, Nav: "sites", Donnees: f})
}

func parcourir(ctx context.Context, d *app.Deps, q string, args []any, f func(*sql.Rows) error) error {
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// formulaire est la donnée du gabarit formulaire : ID nul pour un nouveau site.
type formulaire struct {
	ID int64
	Site
}

func pageNouveau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: i18n.TC(r.Context(), "sites.new.title"), Nav: "sites", Donnees: formulaire{}})
}

func creer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s := lireFormulaire(r)
	id, err := Creer(r.Context(), d, s)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) {
		ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: i18n.TC(r.Context(), "sites.new.title"), Nav: "sites", Donnees: formulaire{Site: s}, Message: messageErreur(r.Context(), err)})
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ecrireJournal(r, d, "sites.audit.created", strings.TrimSpace(s.Nom))
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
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
	ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: s.Nom, Nav: "sites", Donnees: formulaire{ID: id, Site: s}})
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
	s := lireFormulaire(r)
	err = modifier(r.Context(), d, id, s)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) {
		ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: ancien.Nom, Nav: "sites", Donnees: formulaire{ID: id, Site: s}, Message: messageErreur(r.Context(), err)})
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ecrireJournal(r, d, "sites.audit.updated", strings.TrimSpace(s.Nom))
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func ecrireJournal(r *http.Request, d *app.Deps, action, detail string) {
	u := app.UtilisateurDe(r.Context())
	if err := journal.Ecrire(r.Context(), d.DB, &u.ID, u.Nom, nil, action, detail); err != nil {
		log.Printf("sites: journal : %v", err)
	}
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sites: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
