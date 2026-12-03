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
	"text/template/parse"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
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

// Gabarits est un jeu de pages analysées, une par fichier et par langue.
type Gabarits struct {
	pages map[string]map[string]*template.Template // langue → nom → page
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

// navigation est le menu de la baie ; Page.Nav vaut la clé de l'entrée
// active, Libelle la clé de traduction.
var navigation = []struct {
	Cle, URL, Libelle string
	Admin             bool
}{
	{"boitiers", "/devices", "ui.nav.devices", false},
	{"sites", "/sites", "ui.nav.sites", false},
	{"bibliotheque", "/library", "ui.nav.library", false},
	{"scripts", "/scripts", "ui.nav.scripts", false},
	{"sessions", "/sessions", "ui.nav.sessions", false},
	{"journal", "/audit", "ui.nav.audit", true},
	{"utilisateurs", "/users", "ui.nav.users", true},
	{"reglages", "/settings", "ui.nav.settings", true},
	{"profil", "/profile", "ui.nav.profile", false},
}

//go:embed gabarits
var gabarits embed.FS

//go:embed static
var static embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// racines portent, par langue, les gabarits communs (base, nu, onglets) et
// les fonctions liées à la langue ; chaque page en est un clone.
var racines = parLangue(func(langue string) *template.Template {
	return relever(template.Must(template.New("").Funcs(fonctions(langue)).ParseFS(gabarits, "gabarits/*.html")))
})

func parLangue(f func(langue string) *template.Template) map[string]*template.Template {
	m := map[string]*template.Template{}
	for _, l := range i18n.Langues {
		m[l] = f(l)
	}
	return m
}

// Analyser analyse chaque fichier de fsys qui correspond au motif comme une
// page ; le nom d'une page est celui du fichier sans .html. Une page définit
// {{define "contenu"}}, et au besoin "titre", "tete" (fin de <head>) et
// "scripts" (fin de <body>). Chaque page est analysée une fois par langue,
// et les clés de ses {{t "…"}} et {{tn "…"}} sont relevées
// (i18n.NoterUtilisee). Panique sur erreur : les gabarits sont embarqués,
// une erreur est un bug.
func Analyser(fsys fs.FS, motif string) *Gabarits {
	fichiers, err := fs.Glob(fsys, motif)
	if err != nil {
		panic(fmt.Sprintf("ui: motif %q : %v", motif, err))
	}
	g := &Gabarits{pages: map[string]map[string]*template.Template{}}
	for _, l := range i18n.Langues {
		g.pages[l] = map[string]*template.Template{}
		for _, f := range fichiers {
			nom := strings.TrimSuffix(path.Base(f), ".html")
			g.pages[l][nom] = template.Must(template.Must(racines[l].Clone()).ParseFS(fsys, f))
		}
	}
	for _, t := range g.pages[i18n.Defaut] {
		relever(t)
	}
	return g
}

// relever note les clés littérales passées à t et tn dans t et ses
// gabarits associés, et rend t.
func relever(t *template.Template) *template.Template {
	for _, s := range t.Templates() {
		if s.Tree != nil {
			releverNoeud(s.Tree.Root)
		}
	}
	return t
}

func releverNoeud(n parse.Node) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, f := range n.Nodes {
			releverNoeud(f)
		}
	case *parse.ActionNode:
		releverNoeud(n.Pipe)
	case *parse.TemplateNode:
		releverNoeud(n.Pipe)
	case *parse.IfNode:
		releverBranche(&n.BranchNode)
	case *parse.RangeNode:
		releverBranche(&n.BranchNode)
	case *parse.WithNode:
		releverBranche(&n.BranchNode)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, c := range n.Cmds {
			releverNoeud(c)
		}
	case *parse.CommandNode:
		if len(n.Args) > 1 {
			if id, ok := n.Args[0].(*parse.IdentifierNode); ok && (id.Ident == "t" || id.Ident == "tn") {
				if s, ok := n.Args[1].(*parse.StringNode); ok {
					i18n.NoterUtilisee(s.Text)
				}
			}
		}
		for _, a := range n.Args {
			releverNoeud(a)
		}
	}
}

func releverBranche(b *parse.BranchNode) {
	releverNoeud(b.Pipe)
	releverNoeud(b.List)
	releverNoeud(b.ElseList)
}

// Afficher rend la page nommée avec p, dans la langue de la requête
// (i18n.LangueDe).
func Afficher(w http.ResponseWriter, r *http.Request, g *Gabarits, page string, p Page) {
	t, ok := g.pages[i18n.LangueDe(r.Context())][page]
	if !ok {
		log.Printf("ui: page %q inconnue", page)
		Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
		return
	}
	b, err := executer(t, r, p)
	if err != nil {
		log.Printf("ui: page %q : %v", page, err)
		Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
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
			v.Navigation = append(v.Navigation, entree{i18n.TC(r.Context(), n.Libelle), n.URL, n.Cle == p.Nav})
		}
	}
	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, mise, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var pagesErreur = parLangue(func(langue string) *template.Template {
	return relever(template.Must(template.Must(racines[langue].Clone()).Parse(
		`{{define "contenu"}}<div class="box"><span class="tape" style="align-self:flex-start">{{.Donnees}}</span>` +
			`<h3>{{.Message}}</h3><a class="btn" href="/">{{t "ui.error.back"}}</a></div>{{end}}`)))
})

// Erreur rend une page d'erreur avec le code HTTP et un message court.
func Erreur(w http.ResponseWriter, r *http.Request, code int, message string) {
	b, err := executer(pagesErreur[i18n.LangueDe(r.Context())], r, Page{Nu: true, Titre: message, Donnees: code, Message: message})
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
