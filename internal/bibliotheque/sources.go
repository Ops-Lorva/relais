package bibliotheque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/scripts"
	"github.com/Ops-Lorva/relais/internal/sources"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// brancheSource is a source, or one of its folders, in the tree of
// Scripts › Fichiers.
type brancheSource struct {
	SourceID   int64
	Nom        string
	Dossier    string // "" for the source itself
	Profondeur int
	Compte     int
	Courant    bool
}

// Niveau returns the branch's level in the tree (0 for a source, 1 for a
// folder).
func (b brancheSource) Niveau() int { return b.Profondeur }

// Lien returns the address of the list opened on the branch.
func (b brancheSource) Lien() string { return lienFichiersSource(b.SourceID, b.Dossier) }

// lienFichiersSource returns the address of Scripts › Fichiers opened on
// a folder of a source (0: all sources).
func lienFichiersSource(source int64, dossier string) string {
	v := url.Values{}
	if source != 0 {
		v.Set("o", strconv.FormatInt(source, 10))
	}
	if dossier != "" {
		v.Set("path", dossier)
	}
	if q := v.Encode(); q != "" {
		return "/scripts/files?" + q
	}
	return "/scripts/files"
}

// ElementFichier is a configuration of a source, read-only.
type ElementFichier struct {
	ID, SourceID               int64
	Source, Nom, Fichier       string
	Dossier                    string
	Taille                     int64
	SHA512, MD5                string
	Type, Compatibilite, Notes string
}

// TypeLibelle returns the element's type in the given language.
func (e ElementFichier) TypeLibelle(langue string) string {
	return Fichier{Type: e.Type}.TypeLibelle(langue)
}

// vueFichiersSources is the data of the Scripts › Fichiers page.
type vueFichiersSources struct {
	Onglets  []ui.Onglet
	Arbre    []brancheSource
	Tout     bool // no source chosen: all files
	Elements []ElementFichier
}

// vueElement is the data of a source element's page.
type vueElement struct {
	Element  ElementFichier
	Dossiers []Noeud // destinations of a copy
}

// LienSource returns the address of the list opened on the element's
// source.
func (v vueElement) LienSource() string { return lienFichiersSource(v.Element.SourceID, "") }

// LienDossier returns the address of the list opened on its folder.
func (v vueElement) LienDossier() string {
	return lienFichiersSource(v.Element.SourceID, v.Element.Dossier)
}

// manifesteFichier is the part of the fichier.yaml taken into a copy.
type manifesteFichier struct {
	Type          string         `yaml:"type"`
	Compatibilite scripts.Textes `yaml:"compatibilite"`
	Notes         string         `yaml:"notes"`
}

// TypeBibliotheque returns the library type matching a free type
// (fichier.yaml, filter of a file parameter): "ios" → "Image système";
// "Autre" for an unknown type.
func TypeBibliotheque(t string) string { return typeBibliotheque(t) }

// typeBibliotheque returns the library type matching the free type of a
// fichier.yaml.
func typeBibliotheque(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "config", "configuration", "conf":
		return "Configuration"
	case "firmware":
		return "Firmware"
	case "image", "ios", "image système", "image systeme":
		return "Image système"
	case "outil", "tool", "script":
		return "Outil"
	case "licence", "license", "lic":
		return "Licence"
	}
	return "Autre"
}

// elementsFichiers returns the configurations of the active sources.
func elementsFichiers(ctx context.Context, d *app.Deps) ([]ElementFichier, error) {
	l, err := sources.Elements(ctx, d, "fichier")
	if err != nil {
		return nil, err
	}
	v := make([]ElementFichier, 0, len(l))
	for _, e := range l {
		var m manifesteFichier
		if err := yaml.Unmarshal([]byte(e.Manifeste), &m); err != nil {
			return nil, fmt.Errorf("manifeste de l'élément %d : %w", e.ID, err)
		}
		v = append(v, ElementFichier{ID: e.ID, SourceID: e.SourceID, Source: e.Source, Nom: e.Nom, Fichier: path.Base(e.Chemin),
			Dossier: e.Dossier, Taille: e.Taille, SHA512: e.SHA512, MD5: e.MD5, Type: typeBibliotheque(m.Type),
			Compatibilite: m.Compatibilite.String(), Notes: strings.TrimSpace(m.Notes)})
	}
	return v, nil
}

// arbreSources returns the active sources that carry configurations and
// their folders, in Elements order; the branch (source, folder) is marked
// current.
func arbreSources(l []ElementFichier, source int64, dossier string) []brancheSource {
	var a []brancheSource
	racine := -1
	for _, e := range l {
		if racine < 0 || a[racine].SourceID != e.SourceID {
			racine = len(a)
			a = append(a, brancheSource{SourceID: e.SourceID, Nom: e.Source, Courant: e.SourceID == source && dossier == ""})
		}
		a[racine].Compte++
		if e.Dossier == "" {
			continue
		}
		if n := len(a) - 1; n == racine || a[n].Dossier != e.Dossier {
			a = append(a, brancheSource{SourceID: e.SourceID, Nom: e.Dossier, Dossier: e.Dossier, Profondeur: 1,
				Courant: e.SourceID == source && e.Dossier == dossier})
		}
		a[len(a)-1].Compte++
	}
	return a
}

// pageFichiersSources renders Scripts › Fichiers: the files of the active
// sources, read-only, opened on ?o=<source>&path=<dossier>.
func pageFichiersSources(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	q := r.URL.Query()
	var source int64
	if v := q.Get("o"); v != "" {
		id, ok := parametre(v)
		if !ok || id == nil {
			introuvable(w, r)
			return
		}
		source = *id
	}
	dossier := strings.Trim(q.Get("path"), "/")
	elements, err := elementsFichiers(ctx, d)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueFichiersSources{Arbre: arbreSources(elements, source, dossier), Tout: source == 0}
	for _, e := range elements {
		if source == 0 || e.SourceID == source && (dossier == "" || e.Dossier == dossier) {
			v.Elements = append(v.Elements, e)
		}
	}
	if source != 0 && len(v.Elements) == 0 {
		introuvable(w, r)
		return
	}
	if v.Onglets, err = fiche.OngletsScripts(ctx, d, app.UtilisateurDe(ctx), fiche.OngletFichiers); err != nil {
		erreur(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "fichiers-sources", ui.Page{Titre: i18n.TC(ctx, "ui.scripts.files"), Nav: "scripts", Donnees: v})
}

// versFichiersSources leads a source's old addresses in the library
// (/library?source=N&path=…) to Scripts › Fichiers.
func versFichiersSources(w http.ResponseWriter, r *http.Request, v string) {
	source, ok := parametre(v)
	if !ok || source == nil {
		introuvable(w, r)
		return
	}
	http.Redirect(w, r, lienFichiersSource(*source, strings.Trim(r.URL.Query().Get("path"), "/")), http.StatusMovedPermanently)
}

// elementActif returns configuration id of an active source.
func elementActif(ctx context.Context, d *app.Deps, id int64) (ElementFichier, error) {
	l, err := elementsFichiers(ctx, d)
	if err != nil {
		return ElementFichier{}, err
	}
	for _, e := range l {
		if e.ID == id {
			return e, nil
		}
	}
	return ElementFichier{}, errIntrouvable
}

func pageElement(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := elementActif(ctx, d, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueElement{Element: e}
	if v.Dossiers, err = arbre(ctx, d, app.UtilisateurDe(ctx), 0); err != nil {
		erreur(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "source", ui.Page{Titre: e.Nom, Nav: "scripts", Donnees: v})
}

// telechargerElement returns the content of a file of an active source.
func telechargerElement(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := elementActif(ctx, d, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	src, _, err := sources.Ouvrir(ctx, d, e.ID)
	if errors.Is(err, sources.ErrIntrouvable) {
		err = errIntrouvable
	}
	if err != nil {
		erreur(w, r, err)
		return
	}
	defer src.Close()
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.downloaded", e.Source+" · "+e.Fichier); err != nil {
		erreur(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": e.Fichier}))
	w.Header().Set("Content-Length", strconv.FormatInt(e.Taille, 10))
	if _, err := io.Copy(w, src); err != nil {
		log.Printf("bibliotheque: téléchargement de l'élément %d : %v", e.ID, err)
	}
}

// nomLibre returns nom if it is free in the folder, otherwise "nom
// (2).ext", "nom (3).ext"…: a copy never overwrites a file.
func nomLibre(ctx context.Context, d *app.Deps, dossierID int64, nom string) (string, error) {
	ext := path.Ext(nom)
	base := strings.TrimSuffix(nom, ext)
	essai := nom
	for i := 2; ; i++ {
		var n int
		if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ? AND nom = ?`, dossierID, essai).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return essai, nil
		}
		essai = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
}

// CopierElement copies as a stream configuration id of an active source
// into folder dossierID, through the same encrypted write path as an
// upload, and returns the new file's identifier.
func CopierElement(ctx context.Context, d *app.Deps, id, dossierID int64, u *app.Utilisateur) (int64, error) {
	e, err := elementActif(ctx, d, id)
	if err != nil {
		return 0, err
	}
	if err := dossierExiste(ctx, d, dossierID); err != nil {
		return 0, err
	}
	nom, err := nomLibre(ctx, d, dossierID, e.Fichier)
	if err != nil {
		return 0, err
	}
	src, _, err := sources.Ouvrir(ctx, d, e.ID)
	if errors.Is(err, sources.ErrIntrouvable) {
		return 0, errIntrouvable
	}
	if err != nil {
		return 0, err
	}
	defer src.Close()
	fichier, err := ajouter(ctx, d, dossierID, nom, src, u.ID, meta{Type: e.Type, Compatibilite: e.Compatibilite, Notes: e.Notes})
	if err != nil {
		return 0, err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE fichiers SET source_element_id = ? WHERE id = ?`, e.ID, fichier); err != nil {
		return fichier, err
	}
	return fichier, journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.copied", e.Source+" · "+e.Fichier+" → "+nom)
}

func copierElement(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	dossierID, ok := parametre(r.PostFormValue("dossier"))
	if !ok || dossierID == nil {
		introuvable(w, r)
		return
	}
	if err := DossierVisible(r.Context(), d, app.UtilisateurDe(r.Context()), *dossierID); err != nil {
		erreur(w, r, err)
		return
	}
	fichier, err := CopierElement(r.Context(), d, id, *dossierID, app.UtilisateurDe(r.Context()))
	if err != nil && fichier == 0 {
		erreur(w, r, err)
		return
	}
	if err != nil {
		log.Printf("bibliotheque: copie de l'élément %d : %v", id, err)
	}
	http.Redirect(w, r, "/library/files/"+strconv.FormatInt(fichier, 10), http.StatusSeeOther)
}
