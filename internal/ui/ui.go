// Package ui renders the hub's pages: base template (sections rail, fleet
// counter, themes), error page, template functions and static files.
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
	"net/url"
	"path"
	"strings"
	"text/template/parse"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// Page is what a handler passes to Afficher.
type Page struct {
	Titre   string
	Nav     string // current page, filed in its section of the rail: see rangement
	Nu      bool   // page without a rail (login, installation)
	Donnees any
	Message string
	Code    int // HTTP code of the response; 0 means 200
}

// Gabarits is a set of parsed pages, one per file and per language.
type Gabarits struct {
	pages map[string]map[string]*template.Template // language → name → page
}

// vue is the data passed to the templates.
type vue struct {
	Page
	Utilisateur *app.Utilisateur
	Rail        []entree // sections, at the top of the rail
	Bas         []entree // Réglages, at the bottom of the rail
	Compte      *entree
	Initiales   string          // the account's avatar
	Compteur    *CompteBoitiers // box counter; nil without a plugged-in counter
	TitreDoc    string          // content of the "titre" block, or Titre
	Version     string
	// Adresse is the request's address, for the avec function.
	Adresse *url.URL
}

type entree struct {
	Libelle, URL, Icone string
	On                  bool
}

// sections is the rail: five sections, then Réglages (accounts that have
// a page of it, see pagesReglages) at the bottom and the
// account. Libelle is a translation key, Icone a symbol of the sprite.
var sections = []struct {
	Cle, URL, Libelle, Icone string
	Admin, Bas               bool
}{
	{"devices", "/devices", "ui.nav.devices", "i-box", false, false},
	{"sites", "/sites", "ui.nav.sites", "i-site", false, false},
	{"scripts", "/scripts", "ui.nav.scripts", "i-scr", false, false},
	{"library", "/library", "ui.nav.library", "i-lib", false, false},
	{"activity", "/sessions", "ui.nav.activity", "i-act", false, false},
	{"settings", "/settings/devices", "ui.nav.settings", "i-set", true, true},
	{"account", "/account/field", "ui.nav.account", "", false, true},
}

// rangement files the Page.Nav key of each page into its section; an
// absent key maps to itself (a page can name its section).
var rangement = map[string]string{
	"boitiers": "devices", "sites": "sites",
	"scripts": "scripts", "operations": "scripts", "executions": "scripts",
	"bibliotheque": "library",
	"sessions":     "activity", "journal": "activity", "requests": "activity",
	"utilisateurs": "settings", "reglages": "settings",
	"profil": "account", "compte.securite": "account", "compte.terrain": "account", "compte.preferences": "account",
}

// section returns the rail section that files page nav.
func section(nav string) string {
	if s, ok := rangement[nav]; ok {
		return s
	}
	return nav
}

// initiales returns a name's avatar: first letters of the first two
// words, or first two letters of a single word, in capitals.
func initiales(nom string) string {
	mots := strings.Fields(nom)
	var r []rune
	switch {
	case len(mots) == 0:
		return "?"
	case len(mots) == 1:
		r = []rune(mots[0])
		if len(r) > 2 {
			r = r[:2]
		}
	default:
		r = []rune{[]rune(mots[0])[0], []rune(mots[1])[0]}
	}
	return strings.ToUpper(string(r))
}

//go:embed gabarits
var gabarits embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// racines carry, per language, the common templates (base, nu, onglets)
// and the language-bound functions; each page is a clone of them.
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

// Analyser parses each file of fsys that matches the pattern as a page;
// a page's name is the file's without .html. A page defines
// {{define "contenu"}}, and if needed "titre", "tete" (end of <head>) and
// "scripts" (end of <body>). Each page is parsed once per language,
// and the keys of its {{t "…"}} and {{tn "…"}} are recorded
// (i18n.NoterUtilisee). Panics on error: the templates are embedded, an
// error is a bug.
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

// relever records the literal keys passed to t and tn in t and its
// associated templates, and returns t.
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

// Afficher renders the named page with p, in the request's language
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

// Fragment renders template nom of g's page, in the request's language,
// with donnees as its only data: a piece of page that another package
// inserts into its own (template.HTML, already escaped).
func Fragment(r *http.Request, g *Gabarits, page, nom string, donnees any) (template.HTML, error) {
	t, ok := g.pages[i18n.LangueDe(r.Context())][page]
	if !ok {
		return "", fmt.Errorf("ui: page %q inconnue", page)
	}
	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, nom, donnees); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

// executer executes the page in the wanted layout, in memory so that a
// template error does not leave a half-sent page.
func executer(t *template.Template, r *http.Request, p Page) ([]byte, error) {
	v := vue{Page: p, Utilisateur: app.UtilisateurDe(r.Context()), Version: app.Version, Adresse: r.URL}
	var titre bytes.Buffer
	if err := t.ExecuteTemplate(&titre, "titre", v); err != nil {
		return nil, err
	}
	v.TitreDoc = strings.TrimSpace(html.UnescapeString(titre.String()))
	mise := "nu"
	if !p.Nu {
		mise = "base"
		client := v.Utilisateur.IsClient()
		if CompterBoitiers != nil && !client {
			c := CompterBoitiers(r)
			v.Compteur = &c
		}
		actif := section(p.Nav)
		for _, s := range sections {
			if client && s.Cle != "sites" && s.Cle != "account" {
				// A client: its sites and its account, nothing else.
				continue
			}
			adresse := s.URL
			if s.Admin {
				// Réglages: the first page open to the account.
				if adresse = entreeReglages(v.Utilisateur); adresse == "" {
					continue
				}
			}
			if client && s.Cle == "account" {
				adresse = "/account/security"
			}
			e := entree{i18n.TC(r.Context(), s.Libelle), adresse, s.Icone, s.Cle == actif}
			switch {
			case s.Cle == "account":
				v.Compte = &e
			case s.Bas:
				v.Bas = append(v.Bas, e)
			default:
				v.Rail = append(v.Rail, e)
			}
		}
		if v.Utilisateur != nil {
			v.Initiales = initiales(v.Utilisateur.Nom)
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

// Erreur renders an error page with the HTTP code and a short message.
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

// Statique serves the static files (internal/statique); to be mounted on
// "/static/" without stripping the prefix. A folder answers 404.
func Statique() http.Handler {
	return statique.Handler()
}
