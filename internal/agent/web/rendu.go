package web

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/statique"
)

//go:embed gabarits
var gabarits embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Cookies des préférences locales : le thème est le seul réglage local,
// avec la langue.
const (
	cookieTheme  = "relais_theme"
	cookieLangue = "relais_langue"
)

// themes sont les thèmes proposés : system suit le téléphone.
var themes = []string{"system", "light", "dark"}

// Page est ce qu'un gestionnaire passe à afficher.
type Page struct {
	Titre   string // clé de traduction
	Nav     string // entrée active : client, hub, reglages, reseau…
	Donnees any
	// Message est un texte déjà traduit ; Erreur le marque comme un refus.
	Message string
	Erreur  bool
	// Rafraichir recharge la page (ou Vers) toutes les n secondes (0 :
	// jamais).
	Rafraichir int
	Vers       string
	Code       int // 0 vaut 200
}

// vue est la donnée passée aux gabarits.
type vue struct {
	Page
	Langue, Theme string
	Langues       []string
	Technicien    *local.Identite
	Nom           string // nom du boîtier sur le hub
	Navigation    []entree
}

type entree struct {
	Libelle, URL string
	On           bool
}

// navigation : pages du mode client, puis pages technicien (tâche 11).
var navigation = []struct {
	Cle, URL, Libelle string
	Technicien        bool
}{
	{"client", "/", "box.nav.status", false},
	{"reseau", "/reseau", "box.nav.network", true},
	{"console", "/console", "box.nav.console", true},
	{"fichiers", "/fichiers", "box.nav.files", true},
	{"outils", "/outils", "box.nav.tools", true},
	{"scripts", "/scripts", "box.nav.scripts", false},
	{"hub", "/hub", "box.nav.hub", false},
	{"reglages", "/reglages", "box.nav.settings", false},
}

// pages porte, par langue, chaque gabarit de gabarits/ analysé avec
// base.html : une page définit "contenu".
var pages = analyser(gabarits)

func analyser(fsys fs.FS) map[string]map[string]*template.Template {
	fichiers, err := fs.Glob(fsys, "gabarits/*.html")
	if err != nil {
		panic(err)
	}
	m := map[string]map[string]*template.Template{}
	for _, l := range i18n.Langues {
		racine := template.Must(template.New("").Funcs(fonctions(l)).ParseFS(fsys, "gabarits/base.html"))
		m[l] = map[string]*template.Template{}
		for _, f := range fichiers {
			nom := strings.TrimSuffix(path.Base(f), ".html")
			if nom == "base" {
				continue
			}
			m[l][nom] = template.Must(template.Must(racine.Clone()).ParseFS(fsys, f))
		}
	}
	return m
}

func fonctions(langue string) template.FuncMap {
	return template.FuncMap{
		"t":      func(cle string, args ...any) string { return i18n.T(langue, cle, args...) },
		"tn":     func(cle string, n int, args ...any) string { return i18n.TN(langue, cle, n, args...) },
		"langue": func() string { return langue },
		// statique : adresse versionnée d'un fichier statique (cache immuable).
		"statique": statique.Adresse,
	}
}

// langueDe rend la langue de la requête : cookie, sinon Accept-Language,
// sinon anglais.
func langueDe(r *http.Request) string {
	if k, err := r.Cookie(cookieLangue); err == nil && slices.Contains(i18n.Langues, k.Value) {
		return k.Value
	}
	return i18n.Negocier(r.Header.Get("Accept-Language"))
}

func themeDe(r *http.Request) string {
	if k, err := r.Cookie(cookieTheme); err == nil && slices.Contains(themes, k.Value) {
		return k.Value
	}
	return "system"
}

// t traduit dans la langue de la requête.

// afficher rend la page nommée avec p.
func (a *appli) afficher(w http.ResponseWriter, r *http.Request, page string, p Page) {
	langue := langueDe(r)
	g, ok := pages[langue][page]
	if !ok {
		log.Printf("page web : gabarit %q inconnu", page)
		http.Error(w, i18n.T(langueDe(r), "box.error.internal"), http.StatusInternalServerError)
		return
	}
	v := vue{Page: p, Langue: langue, Theme: themeDe(r), Langues: i18n.Langues, Nom: a.s.Hub().Nom}
	if id, ok := identiteDe(r.Context()); ok {
		v.Technicien = &id
	}
	for _, n := range navigation {
		if n.Technicien && v.Technicien == nil {
			continue
		}
		v.Navigation = append(v.Navigation, entree{i18n.T(langue, n.Libelle), n.URL, n.Cle == p.Nav})
	}
	var b bytes.Buffer
	if err := g.ExecuteTemplate(&b, "base", v); err != nil {
		log.Printf("page web : %s : %v", page, err)
		http.Error(w, i18n.T(langueDe(r), "box.error.internal"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if p.Code != 0 {
		w.WriteHeader(p.Code)
	}
	w.Write(b.Bytes())
}

// interdire répond 403 sans rien dire du boîtier.
func interdire(w http.ResponseWriter) {
	http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
}

// mauvaiseRequete répond 400.
func mauvaiseRequete(w http.ResponseWriter, r *http.Request, err error) {
	http.Error(w, i18n.T(langueDe(r), "box.error.bad_request"), http.StatusBadRequest)
	if err != nil {
		log.Printf("page web : %s %s : %v", r.Method, r.URL.Path, err)
	}
}
