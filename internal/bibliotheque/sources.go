package bibliotheque

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/scripts"
	"github.com/Ops-Lorva/relais/internal/sources"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// brancheSource est une source, ou un de ses dossiers, dans l'arbre
// « Sources » affiché sous celui de l'utilisateur.
type brancheSource struct {
	SourceID   int64
	Nom        string
	Dossier    string // "" pour la source elle-même
	Profondeur int
	Compte     int
	Courant    bool
}

// Niveau rend le niveau de la branche dans l'arbre (1 à 3).
func (b brancheSource) Niveau() int { return min(b.Profondeur+1, 3) }

// Retrait rend le décalage, en pixels, de la branche dans l'arbre.
func (b brancheSource) Retrait() int { return 14 + 16*b.Profondeur }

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

// vueSource est un dossier d'une source affiché dans la bibliothèque.
type vueSource struct {
	ID       int64
	Nom      string
	Dossier  string
	Elements []ElementFichier
}

// vueElement est la donnée de la page d'un élément de source.
type vueElement struct {
	Element  ElementFichier
	Dossiers []Noeud // destinations d'une copie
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

// afficherSource rend la bibliothèque ouverte sur un dossier d'une source
// (dossier vide : toute la source).
func afficherSource(w http.ResponseWriter, r *http.Request, d *app.Deps, source int64, dossier string) {
	ctx := r.Context()
	liste, err := arbre(ctx, d, app.UtilisateurDe(ctx), 0)
	if err != nil {
		erreur(w, r, err)
		return
	}
	elements, err := elementsFichiers(ctx, d)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueBibliotheque{Types: choixTypes(), Sources: arbreSources(elements, source, dossier)}
	for _, n := range liste {
		if n.SiteID == 0 {
			v.Arbre = append(v.Arbre, n)
		}
	}
	v.Stockage, v.Disque = stockage(d)
	for _, e := range elements {
		if e.SourceID != source || dossier != "" && e.Dossier != dossier {
			continue
		}
		if v.Source == nil {
			v.Source = &vueSource{ID: source, Nom: e.Source, Dossier: dossier}
		}
		v.Source.Elements = append(v.Source.Elements, e)
	}
	if v.Source == nil {
		introuvable(w, r)
		return
	}
	ui.Afficher(w, r, gabarits, "bibliotheque", ui.Page{Titre: i18n.TC(ctx, "library.title"), Nav: "bibliotheque", Refaite: true, Donnees: v})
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
	ui.Afficher(w, r, gabarits, "source", ui.Page{Titre: e.Nom, Nav: "bibliotheque", Refaite: true, Donnees: v})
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
