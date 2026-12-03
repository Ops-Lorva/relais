// Package ui rend les pages du hub : gabarit de base (baie, navigation,
// thèmes), page d'erreur, fonctions de gabarit et fichiers statiques.
package ui

import (
	"bytes"
	"embed"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Page est ce qu'un gestionnaire passe à Afficher.
type Page struct {
	Titre   string
	Nav     string // entrée de navigation active : voir navigation
	Nu      bool   // page sans baie ni navigation (connexion, installation)
	Donnees any
	Message string
	Code    int // code HTTP de la réponse ; 0 vaut 200
}

// Gabarits est un jeu de pages analysées, une par fichier.
type Gabarits struct {
	pages map[string]*template.Template
}

// vue est la donnée passée aux gabarits.
type vue struct {
	Page
	Utilisateur *app.Utilisateur
	Baie        []Unite
	Navigation  []entree
	TitreDoc    string // contenu du bloc "titre", ou Titre
	Version     string
}

type entree struct {
	Libelle, URL string
	On           bool
}

// navigation est le menu de la baie ; Page.Nav vaut la clé de l'entrée active.
var navigation = []struct {
	Cle, URL, Libelle string
	Admin             bool
}{
	{"boitiers", "/devices", "Boîtiers", false},
	{"sites", "/sites", "Sites", false},
	{"bibliotheque", "/library", "Bibliothèque", false},
	{"scripts", "/scripts", "Scripts", false},
	{"sessions", "/sessions", "Sessions", false},
	{"journal", "/audit", "Journal", true},
	{"utilisateurs", "/users", "Utilisateurs", true},
	{"reglages", "/settings", "Réglages", true},
	{"profil", "/profile", "Mon profil", false},
}

//go:embed gabarits
var gabarits embed.FS

//go:embed static
var static embed.FS

// racine porte les gabarits communs (base, nu) et les fonctions ; chaque
// page en est un clone.
var racine = template.Must(template.New("").Funcs(fonctions).ParseFS(gabarits, "gabarits/*.html"))

// Analyser analyse chaque fichier de fsys qui correspond au motif comme une
// page ; le nom d'une page est celui du fichier sans .html. Une page définit
// {{define "contenu"}}, et au besoin "titre", "tete" (fin de <head>) et
// "scripts" (fin de <body>). Panique sur erreur : les gabarits sont
// embarqués, une erreur est un bug.
func Analyser(fsys fs.FS, motif string) *Gabarits {
	fichiers, err := fs.Glob(fsys, motif)
	if err != nil {
		panic(fmt.Sprintf("ui: motif %q : %v", motif, err))
	}
	g := &Gabarits{pages: map[string]*template.Template{}}
	for _, f := range fichiers {
		nom := strings.TrimSuffix(path.Base(f), ".html")
		g.pages[nom] = template.Must(template.Must(racine.Clone()).ParseFS(fsys, f))
	}
	return g
}

// Afficher rend la page nommée avec p.
func Afficher(w http.ResponseWriter, r *http.Request, g *Gabarits, page string, p Page) {
	t, ok := g.pages[page]
	if !ok {
		log.Printf("ui: page %q inconnue", page)
		Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
		return
	}
	b, err := executer(t, r, p)
	if err != nil {
		log.Printf("ui: page %q : %v", page, err)
		Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if p.Code != 0 {
		w.WriteHeader(p.Code)
	}
	w.Write(b)
}

// executer exécute la page dans la mise en page voulue, en mémoire pour
// qu'une erreur de gabarit ne laisse pas une page à moitié envoyée.
func executer(t *template.Template, r *http.Request, p Page) ([]byte, error) {
	v := vue{Page: p, Utilisateur: app.UtilisateurDe(r.Context()), Version: app.Version}
	var titre bytes.Buffer
	if err := t.ExecuteTemplate(&titre, "titre", v); err != nil {
		return nil, err
	}
	v.TitreDoc = strings.TrimSpace(html.UnescapeString(titre.String()))
	mise := "nu"
	if !p.Nu {
		mise = "base"
		if Baie != nil {
			v.Baie = Baie(r)
		}
		for _, n := range navigation {
			if n.Admin && !v.Utilisateur.EstAdmin() {
				continue
			}
			v.Navigation = append(v.Navigation, entree{n.Libelle, n.URL, n.Cle == p.Nav})
		}
	}
	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, mise, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var pageErreur = template.Must(template.Must(racine.Clone()).Parse(
	`{{define "contenu"}}<div class="box"><span class="tape" style="align-self:flex-start">{{.Donnees}}</span>` +
		`<h3>{{.Message}}</h3><a class="btn" href="/">Retour</a></div>{{end}}`))

// Erreur rend une page d'erreur avec le code HTTP et un message court.
func Erreur(w http.ResponseWriter, r *http.Request, code int, message string) {
	b, err := executer(pageErreur, r, Page{Nu: true, Titre: message, Donnees: code, Message: message})
	if err != nil {
		log.Printf("ui: page d'erreur : %v", err)
		http.Error(w, message, code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	w.Write(b)
}

// Statique sert les fichiers statiques ; à monter sur "/static/" sans
// retirer le préfixe (le chemin /static/x correspond au fichier static/x).
// Un dossier répond 404 : pas de liste des fichiers.
func Statique() http.Handler {
	return http.FileServerFS(sansDossiers{static})
}

// sansDossiers cache les dossiers d'un système de fichiers : Open les
// donne pour inexistants.
type sansDossiers struct{ fs.FS }

func (s sansDossiers) Open(nom string) (fs.File, error) {
	f, err := s.FS.Open(nom)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}
