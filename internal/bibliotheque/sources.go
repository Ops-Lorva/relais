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

// brancheSource est une source, ou un de ses dossiers, dans l'arbre de
// Scripts › Fichiers.
type brancheSource struct {
	SourceID   int64
	Nom        string
	Dossier    string // "" pour la source elle-même
	Profondeur int
	Compte     int
	Courant    bool
}

// Niveau rend le niveau de la branche dans l'arbre (0 pour une source,
// 1 pour un dossier).
func (b brancheSource) Niveau() int { return b.Profondeur }

// Lien rend l'adresse de la liste ouverte sur la branche.
func (b brancheSource) Lien() string { return lienFichiersSource(b.SourceID, b.Dossier) }

// lienFichiersSource rend l'adresse de Scripts › Fichiers ouverte sur un
// dossier d'une source (0 : toutes les sources).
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

// ElementFichier est une configuration d'une source, en lecture seule.
type ElementFichier struct {
	ID, SourceID               int64
	Source, Nom, Fichier       string
	Dossier                    string
	Taille                     int64
	SHA512, MD5                string
	Type, Compatibilite, Notes string
}

// TypeLibelle rend le type de l'élément dans la langue donnée.
func (e ElementFichier) TypeLibelle(langue string) string {
	return Fichier{Type: e.Type}.TypeLibelle(langue)
}

// vueFichiersSources est la donnée de la page Scripts › Fichiers.
type vueFichiersSources struct {
	Onglets  []ui.Onglet
	Arbre    []brancheSource
	Tout     bool // aucune source choisie : tous les fichiers
	Elements []ElementFichier
}

// vueElement est la donnée de la page d'un élément de source.
type vueElement struct {
	Element  ElementFichier
	Dossiers []Noeud // destinations d'une copie
}

// LienSource rend l'adresse de la liste ouverte sur la source de l'élément.
func (v vueElement) LienSource() string { return lienFichiersSource(v.Element.SourceID, "") }

// LienDossier rend l'adresse de la liste ouverte sur son dossier.
func (v vueElement) LienDossier() string {
	return lienFichiersSource(v.Element.SourceID, v.Element.Dossier)
}

// manifesteFichier est la part du fichier.yaml reprise dans une copie.
type manifesteFichier struct {
	Type          string         `yaml:"type"`
	Compatibilite scripts.Textes `yaml:"compatibilite"`
	Notes         string         `yaml:"notes"`
}

// TypeBibliotheque rend le type de la bibliothèque qui correspond à un
// type libre (fichier.yaml, filtre d'un paramètre fichier) : « ios » →
// « Image système » ; « Autre » pour un type inconnu.
func TypeBibliotheque(t string) string { return typeBibliotheque(t) }

// typeBibliotheque rend le type de la bibliothèque qui correspond au type
// libre d'un fichier.yaml.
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

// elementsFichiers rend les configurations des sources actives.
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

// arbreSources rend les sources actives qui portent des configurations et
// leurs dossiers, dans l'ordre de Elements ; la branche (source, dossier)
// est marquée courante.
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

// pageFichiersSources rend Scripts › Fichiers : les fichiers des sources
// actives, en lecture seule, ouverts sur ?o=<source>&path=<dossier>.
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

// versFichiersSources mène les anciennes adresses d'une source dans la
// bibliothèque (/library?source=N&path=…) à Scripts › Fichiers.
func versFichiersSources(w http.ResponseWriter, r *http.Request, v string) {
	source, ok := parametre(v)
	if !ok || source == nil {
		introuvable(w, r)
		return
	}
	http.Redirect(w, r, lienFichiersSource(*source, strings.Trim(r.URL.Query().Get("path"), "/")), http.StatusMovedPermanently)
}

// elementActif rend la configuration id d'une source active.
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

// telechargerElement rend le contenu d'un fichier d'une source active.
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

// nomLibre rend nom s'il est libre dans le dossier, sinon « nom (2).ext »,
// « nom (3).ext »… : une copie n'écrase jamais un fichier.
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

// CopierElement copie en flux la configuration id d'une source active dans
// le dossier dossierID, par le même chemin d'écriture chiffrée qu'un envoi,
// et rend l'identifiant du nouveau fichier.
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
