// Package ui rend les pages du hub : gabarit de base (rail des sections,
// compteur du parc, thèmes), page d'erreur, fonctions de gabarit et
// fichiers statiques.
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

// Page est ce qu'un gestionnaire passe à Afficher.
type Page struct {
	Titre   string
	Nav     string // page courante, rangée dans sa section du rail : voir rangement
	Nu      bool   // page sans rail (connexion, installation)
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
	Rail        []entree // sections, en haut du rail
	Bas         []entree // Réglages, en bas du rail
	Compte      *entree
	Initiales   string          // avatar du compte
	Compteur    *CompteBoitiers // compteur des boîtiers ; nil sans compteur branché
	TitreDoc    string          // contenu du bloc "titre", ou Titre
	Version     string
	// Adresse est l'adresse de la requête, pour la fonction avec.
	Adresse *url.URL
}

type entree struct {
	Libelle, URL, Icone string
	On                  bool
}

// sections est le rail : cinq sections, puis Réglages (comptes qui en
// ont une page, voir pagesReglages) en bas et le
// compte. Libelle est une clé de traduction, Icone un symbole du sprite.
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

// rangement range la clé Page.Nav de chaque page dans sa section ; une clé
// absente vaut elle-même (une page peut nommer sa section).
var rangement = map[string]string{
	"boitiers": "devices", "sites": "sites",
	"scripts": "scripts", "operations": "scripts", "executions": "scripts",
	"bibliotheque": "library",
	"sessions":     "activity", "journal": "activity",
	"utilisateurs": "settings", "reglages": "settings",
	"profil": "account", "compte.securite": "account", "compte.terrain": "account", "compte.preferences": "account",
}

// section rend la section du rail qui range la page nav.
func section(nav string) string {
	if s, ok := rangement[nav]; ok {
		return s
	}
	return nav
}

// initiales rend l'avatar d'un nom : premières lettres des deux premiers
// mots, ou deux premières lettres d'un mot seul, en capitales.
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

// Fragment rend le gabarit nom de la page de g, dans la langue de la
// requête, avec donnees pour seule donnée : un morceau de page qu'un
// autre paquet insère dans la sienne (template.HTML, déjà échappé).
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

// executer exécute la page dans la mise en page voulue, en mémoire pour
// qu'une erreur de gabarit ne laisse pas une page à moitié envoyée.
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
		if CompterBoitiers != nil {
			c := CompterBoitiers(r)
			v.Compteur = &c
		}
		actif := section(p.Nav)
		for _, s := range sections {
			adresse := s.URL
			if s.Admin {
				// Réglages : la première page ouverte au compte.
				if adresse = entreeReglages(v.Utilisateur); adresse == "" {
					continue
				}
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

// Statique sert les fichiers statiques (internal/statique) ; à monter sur
// "/static/" sans retirer le préfixe. Un dossier répond 404.
func Statique() http.Handler {
	return statique.Handler()
}
