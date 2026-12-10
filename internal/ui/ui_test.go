package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// pagesTest imitates a feature package's gabarits/ folder.
var pagesTest = fstest.MapFS{
	"gabarits/liste.html": {Data: []byte(`{{define "titre"}}Boîtiers{{end}}` +
		`{{define "contenu"}}<h3>Boîtiers</h3><p id="d">{{.Donnees}}</p><p id="m">{{.Message}}</p>{{end}}`)},
	"gabarits/console.html": {Data: []byte(`{{define "contenu"}}<div class="term"></div>{{end}}` +
		`{{define "scripts"}}<script src="/static/js/terminal.js"></script>{{end}}`)},
	"gabarits/connexion.html": {Data: []byte(`{{define "contenu"}}<form class="box">{{.Message}}</form>{{end}}`)},
	"gabarits/compte.html":    {Data: []byte(`{{define "contenu"}}{{template "entete-compte" $}}{{end}}`)},
	"gabarits/activite.html":  {Data: []byte(`{{define "contenu"}}{{template "onglets-activite" $}}{{end}}`)},
}

// rendre renders the page in French, the language of the milestone 1
// tests.
func rendre(t *testing.T, u *app.Utilisateur, page string, p Page) string {
	t.Helper()
	return rendreEn(t, "fr", u, page, p)
}

func rendreEn(t *testing.T, langue string, u *app.Utilisateur, page string, p Page) string {
	t.Helper()
	g := Analyser(pagesTest, "gabarits/*.html")
	r := httptest.NewRequest("GET", "/devices", nil)
	if langue != "" {
		r = apptest.EnLangue(r, langue)
	}
	if u != nil {
		r = r.WithContext(app.AvecUtilisateur(r.Context(), u))
	}
	w := httptest.NewRecorder()
	Afficher(w, r, g, page, p)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type %q", ct)
	}
	return w.Body.String()
}

func avecCompteur(t *testing.T, p *CompteBoitiers) {
	t.Helper()
	ancienne := CompterBoitiers
	if p == nil {
		CompterBoitiers = nil
	} else {
		CompterBoitiers = func(*http.Request) CompteBoitiers { return *p }
	}
	t.Cleanup(func() { CompterBoitiers = ancienne })
}

// entre returns the piece of html between debut (included) and the first
// fin that follows.
func entre(t *testing.T, html, debut, fin string) string {
	t.Helper()
	i := strings.Index(html, debut)
	if i < 0 {
		t.Fatalf("%q absent", debut)
	}
	j := strings.Index(html[i:], fin)
	if j < 0 {
		t.Fatalf("%q sans %q", debut, fin)
	}
	return html[i : i+j+len(fin)]
}

func dansLOrdre(t *testing.T, html string, mots ...string) {
	t.Helper()
	pos := 0
	for _, m := range mots {
		i := strings.Index(html[pos:], m)
		if i < 0 {
			t.Fatalf("%q absent ou hors ordre", m)
		}
		pos += i + len(m)
	}
}

// TestRailSections: the rail carries the 5 sections, Réglages and the
// account, in place of the rack and the 13-entry menu.
func TestRailSections(t *testing.T) {
	avecCompteur(t, &CompteBoitiers{EnLigne: 5, HorsLigne: 1})
	admin := &app.Utilisateur{ID: 1, Nom: "Admin Test", Role: "admin"}
	html := rendre(t, admin, "liste", Page{Nav: "boitiers", Donnees: "x<y", Message: "Enregistré <ok>"})
	rail := entre(t, html, `<nav class="rail"`, "</nav>")
	dansLOrdre(t, rail, `aria-label="Sections"`, ">Relais<",
		`href="/devices"`, "#i-box", "Boîtiers<", `href="/sites"`, "#i-site", "Sites<", `href="/scripts"`, "#i-scr", "Scripts<",
		`href="/library"`, "#i-lib", "Bibliothèque<", `href="/sessions"`, "#i-act", "Activité<",
		`class="grow"`, `class="parc"`, `href="/settings/devices"`, "#i-set", "Réglages<", `href="/account/field"`, `class="av"`, ">AT<", `class="sr">Mon compte<`)
	if strings.Count(rail, `class="on"`) != 1 || !strings.Contains(rail, `class="on" href="/devices" aria-current="page"`) {
		t.Error("Boîtiers non marqué seul actif")
	}
	for _, m := range []string{"/operations", "/executions", "/audit", "/users", "/equipment", "/configs", "Mon profil", "Parc"} {
		if strings.Contains(rail, m) {
			t.Errorf("rail avec %q", m)
		}
	}
	for _, m := range []string{"rackcol", `class="unit`, `class="baie"`} {
		if strings.Contains(html, m) {
			t.Errorf("baie encore rendue : %q", m)
		}
	}
	for _, m := range []string{`<div class="app">`, `<div class="main">`, `<main class="page">`, "<title>Boîtiers · Relais</title>",
		`<p id="d">x&lt;y</p>`, `<p id="m">Enregistré &lt;ok&gt;</p>`, `href="` + statique.Adresse("relais.css") + `"`, `src="/static/js/theme.js"`,
		`<link rel="preload" href="` + statique.Adresse("fonts/barlow-latin-400-normal.woff2") + `" as="font" type="font/woff2" crossorigin>`,
		`<link rel="preload" href="` + statique.Adresse("fonts/barlow-semi-condensed-latin-700-normal.woff2") + `" as="font" type="font/woff2" crossorigin>`} {
		if !strings.Contains(html, m) {
			t.Errorf("page sans %q", m)
		}
	}
	// All the weights drawn at the first render of the hub's pages are
	// preloaded: a font arriving afterwards rewraps the text and moves what
	// follows.
	for _, f := range []string{"barlow-latin-500", "barlow-latin-600", "barlow-latin-700", "jetbrains-mono-latin-400", "jetbrains-mono-latin-600"} {
		if !strings.Contains(html, `<link rel="preload" href="`+statique.Adresse("fonts/"+f+"-normal.woff2")+`" as="font"`) {
			t.Errorf("police %s non préchargée", f)
		}
	}
	for _, id := range []string{"i-box", "i-site", "i-scr", "i-lib", "i-act", "i-set", "c-on", "c-none", "i-term", "i-play",
		"i-save", "i-up", "i-pen", "i-file", "i-dir", "i-lock", "i-search"} {
		if !strings.Contains(html, `<symbol id="`+id+`"`) {
			t.Errorf("sprite sans %s", id)
		}
	}
}

// TestRailReglagesAdminSeulement: Réglages is only offered to admins.
func TestRailReglagesAdminSeulement(t *testing.T) {
	avecCompteur(t, nil)
	tech := &app.Utilisateur{ID: 2, Nom: "Léa Martin", Role: "technicien", Droits: droits.Technicien()}
	rail := entre(t, rendre(t, tech, "liste", Page{Nav: "boitiers"}), `<nav class="rail"`, "</nav>")
	if strings.Contains(rail, "/settings") || strings.Contains(rail, "Réglages") {
		t.Error("technicien : Réglages dans le rail")
	}
	dansLOrdre(t, rail, "Boîtiers", "Sites", "Scripts", "Bibliothèque", "Activité", `href="/account/field"`, ">LM<")
}

// TestNavAnciennesClesRangees: the Nav key of each existing page lights
// up its section.
func TestNavAnciennesClesRangees(t *testing.T) {
	avecCompteur(t, nil)
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	for nav, url := range map[string]string{
		"boitiers": "/devices", "sites": "/sites", "scripts": "/scripts", "operations": "/scripts", "executions": "/scripts",
		"bibliotheque": "/library", "sessions": "/sessions", "journal": "/sessions", "requests": "/sessions",
		"utilisateurs": "/settings/devices", "reglages": "/settings/devices", "profil": "/account/field",
		"compte.securite": "/account/field", "compte.terrain": "/account/field", "compte.preferences": "/account/field",
	} {
		rail := entre(t, rendre(t, admin, "liste", Page{Nav: nav}), `<nav class="rail"`, "</nav>")
		if strings.Count(rail, `class="on"`) != 1 || !strings.Contains(rail, `class="on" href="`+url+`" aria-current="page"`) {
			t.Errorf("Nav %q : %s non actif seul", nav, url)
		}
	}
	rail := entre(t, rendre(t, admin, "liste", Page{}), `<nav class="rail"`, "</nav>")
	if strings.Contains(rail, `class="on"`) {
		t.Error("sans Nav : une section active")
	}
}

// TestCompteurParc: the fleet counter replaces the rack, online and
// offline, leading to the list of offline boxes.
func TestCompteurParc(t *testing.T) {
	avecCompteur(t, &CompteBoitiers{EnLigne: 12, HorsLigne: 3})
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	for langue, titre := range map[string]string{"fr": "En ligne / hors ligne", "en": "Online / offline", "es": "En línea / fuera de línea"} {
		parc := entre(t, rendreEn(t, langue, admin, "liste", Page{}), `<a class="parc"`, "</a>")
		dansLOrdre(t, parc, `href="/devices?f=off"`, `title="`+titre+`"`, `class="ok"`, ">12<", `class="off"`, ">3<")
	}
	avecCompteur(t, nil)
	if strings.Contains(rendre(t, admin, "liste", Page{}), `class="parc"`) {
		t.Error("compteur sans parc")
	}
}

// TestPlusDeStyle06: every page has the 0.7 look; the style sheet no
// longer keeps any 0.6 rule (main.page.v06).
func TestPlusDeStyle06(t *testing.T) {
	avecCompteur(t, nil)
	html := rendre(t, &app.Utilisateur{Role: "admin"}, "liste", Page{})
	if !strings.Contains(html, `<main class="page">`) {
		t.Error("page encore marquée v06")
	}
	css, err := os.ReadFile("../statique/static/relais.css")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(css), ".v06") {
		t.Error("règle .v06 dans relais.css")
	}
}

func TestBaseEnAnglaisEtEspagnol(t *testing.T) {
	avecCompteur(t, &CompteBoitiers{EnLigne: 1})
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	cas := []struct {
		langue string
		mots   []string
	}{
		{"en", []string{`<html lang="en">`, "Devices", "Sites", "Scripts", "Library", "Activity", "Settings", "My account"}},
		{"es", []string{`<html lang="es">`, "Equipos", "Sitios", "Scripts", "Biblioteca", "Actividad", "Ajustes", "Mi cuenta"}},
		{"fr", []string{`<html lang="fr">`, "Boîtiers", "Activité", "Réglages", "Mon compte"}},
		// Without a language in the context: English.
		{"", []string{`<html lang="en">`, "Devices", "My account"}},
	}
	for _, c := range cas {
		dansLOrdre(t, rendreEn(t, c.langue, admin, "liste", Page{Nav: "boitiers"}), c.mots...)
	}
}

func TestPageNueTraduite(t *testing.T) {
	html := rendreEn(t, "es", nil, "connexion", Page{Nu: true, Titre: "Acceso"})
	if !strings.Contains(html, `<html lang="es">`) {
		t.Error("page nue sans lang=es")
	}
}

// TestOngletsCompteEtActivite: Mon compte in three tabs; Activité shows
// the Journal to admins only.
func TestOngletsCompteEtActivite(t *testing.T) {
	avecCompteur(t, nil)
	admin := &app.Utilisateur{Nom: "Bruno", Role: "admin"}
	html := rendreEn(t, "en", admin, "compte", Page{Nav: "compte.terrain"})
	dansLOrdre(t, html, "<h1>My account</h1>", "Bruno · admin", `action="/logout"`, "Sign out", `<nav class="tabs"`,
		`href="/account/security">Security`, `class="on" href="/account/field" aria-current="page">Field access`, `href="/account/preferences">Preferences`)
	html = rendre(t, admin, "activite", Page{Nav: "journal"})
	dansLOrdre(t, html, "<h1>Activité</h1>", `href="/sessions">Sessions`, `class="on" href="/audit" aria-current="page">Journal`)
	tech := &app.Utilisateur{Nom: "Léa", Role: "technicien", Droits: droits.Technicien()}
	if html = rendre(t, tech, "activite", Page{Nav: "sessions"}); strings.Contains(html, "/audit") {
		t.Error("Journal pour un technicien")
	}
}

// TestActivityRequestsTab: the command requests tab, between Sessions and
// the journal, for whoever may approve them (ssh.declare).
func TestActivityRequestsTab(t *testing.T) {
	avecCompteur(t, nil)
	admin := &app.Utilisateur{Nom: "Bruno", Role: "admin"}
	html := rendreEn(t, "en", admin, "activite", Page{Nav: "requests"})
	dansLOrdre(t, html, `href="/sessions">Sessions`, `class="on" href="/activity/requests" aria-current="page">Requests`, `href="/audit">`)
	tech := &app.Utilisateur{Nom: "Léa", Role: "technicien", Droits: droits.Technicien()}
	if html = rendre(t, tech, "activite", Page{Nav: "sessions"}); !strings.Contains(html, `href="/activity/requests"`) {
		t.Error("no requests tab with ssh.declare")
	}
	delete(tech.Droits, droits.SSHDeclare)
	if html = rendre(t, tech, "activite", Page{Nav: "sessions"}); strings.Contains(html, "/activity/requests") {
		t.Error("requests tab without ssh.declare")
	}
}

func TestTitreParDefautEtScripts(t *testing.T) {
	avecCompteur(t, nil)
	html := rendre(t, &app.Utilisateur{Role: "admin"}, "console", Page{Titre: "Relais-04"})
	for _, m := range []string{"<title>Relais-04 · Relais</title>", `<script src="/static/js/terminal.js"></script>`} {
		if !strings.Contains(html, m) {
			t.Errorf("page sans %q", m)
		}
	}
	if i, j := strings.Index(html, "terminal.js"), strings.Index(html, "</body>"); i > j {
		t.Error("bloc scripts hors de la fin du body")
	}
}

func TestPageNue(t *testing.T) {
	avecCompteur(t, &CompteBoitiers{EnLigne: 4})
	html := rendre(t, nil, "connexion", Page{Nu: true, Titre: "Connexion", Message: "Identifiants refusés"})
	if strings.Contains(html, `class="rail"`) || strings.Contains(html, `class="parc"`) {
		t.Error("page nue avec rail")
	}
	for _, m := range []string{`class="login"`, `<form class="box">`, "Identifiants refusés", "<title>Connexion · Relais</title>"} {
		if !strings.Contains(html, m) {
			t.Errorf("page nue sans %q", m)
		}
	}
}

func TestErreur(t *testing.T) {
	for langue, retour := range map[string]string{"fr": "Retour", "en": "Back", "es": "Volver"} {
		r := apptest.EnLangue(httptest.NewRequest("GET", "/devices/9", nil), langue)
		w := httptest.NewRecorder()
		Erreur(w, r, http.StatusNotFound, "Introuvable <x>")
		if w.Code != http.StatusNotFound {
			t.Fatalf("code %d", w.Code)
		}
		b := w.Body.String()
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
			!strings.Contains(b, "Introuvable &lt;x&gt;") || !strings.Contains(b, "404") ||
			!strings.Contains(b, ">"+retour+"</a>") || !strings.Contains(b, `<html lang="`+langue+`">`) {
			t.Errorf("page d'erreur %s : %s", langue, b)
		}
	}
}

func TestPageInconnueTraduite(t *testing.T) {
	g := Analyser(pagesTest, "gabarits/*.html")
	for langue, veut := range map[string]string{"fr": "Erreur interne", "en": "Internal error", "es": "Error interno"} {
		w := httptest.NewRecorder()
		Afficher(w, apptest.EnLangue(httptest.NewRequest("GET", "/", nil), langue), g, "absente", Page{})
		if !strings.Contains(w.Body.String(), veut) {
			t.Errorf("%s : page sans %q", langue, veut)
		}
	}
}

// TestClesRelevees: Analyser records the keys of the literal {{t}} and
// {{tn}}, even nested, for TestClesUtiliseesConnues.
func TestClesRelevees(t *testing.T) {
	Analyser(fstest.MapFS{"g/p.html": {Data: []byte(
		`{{define "contenu"}}{{t "test.ui.a"}}{{if true}}{{tn "test.ui.b" 2}}{{end}}` +
			`{{range .Donnees}}{{printf "%s" (t "test.ui.c" 1)}}{{end}}{{t .Message}}{{end}}`)}}, "g/*.html")
	vues := i18n.Utilisees()
	for _, c := range []string{"test.ui.a", "test.ui.b", "test.ui.c", "ui.nav.logout"} {
		if !slices.Contains(vues, c) {
			t.Errorf("%q non relevée : %v", c, vues)
		}
	}
}

func TestPageInconnue(t *testing.T) {
	g := Analyser(pagesTest, "gabarits/*.html")
	w := httptest.NewRecorder()
	Afficher(w, httptest.NewRequest("GET", "/", nil), g, "absente", Page{})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("code %d", w.Code)
	}
}

func TestAfficherAvecCode(t *testing.T) {
	g := Analyser(pagesTest, "gabarits/*.html")
	w := httptest.NewRecorder()
	Afficher(w, httptest.NewRequest("POST", "/devices", nil), g, "liste", Page{Code: http.StatusUnprocessableEntity, Message: "Nom requis"})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("code %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type %q", ct)
	}
	if !strings.Contains(w.Body.String(), "Nom requis") {
		t.Errorf("corps sans le message")
	}
}

func TestStatiqueSansListe(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/static/", Statique())
	for _, chemin := range []string{"/static/", "/static/js/", "/static/vendor/xterm/", "/static/fonts"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s : code %d, attendu 404", chemin, w.Code)
		}
		if strings.Contains(w.Body.String(), "relais.css") || strings.Contains(w.Body.String(), "theme.js") ||
			strings.Contains(w.Body.String(), ".woff2") || strings.Contains(w.Body.String(), "xterm.js") {
			t.Errorf("%s : liste des fichiers affichée", chemin)
		}
	}
}

func TestStatique(t *testing.T) {
	cas := map[string]string{
		"/static/vendor/xterm/xterm.js":                       "javascript",
		"/static/vendor/xterm/addon-fit.js":                   "javascript",
		"/static/vendor/xterm/xterm.css":                      "text/css",
		"/static/relais.css":                                  "text/css",
		"/static/js/theme.js":                                 "javascript",
		"/static/js/afficher.js":                              "javascript",
		"/static/fonts/barlow-latin-400-normal.woff2":         "font/woff2",
		"/static/fonts/jetbrains-mono-latin-600-normal.woff2": "font/woff2",
	}
	mux := http.NewServeMux()
	mux.Handle("/static/", Statique())
	for chemin, type_ := range cas {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusOK {
			t.Errorf("%s : code %d", chemin, w.Code)
			continue
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, type_) {
			t.Errorf("%s : Content-Type %q", chemin, ct)
		}
	}
}

// TestCSSSansRessourceExterne: no font or sheet loaded from outside the hub.
func TestCSSSansRessourceExterne(t *testing.T) {
	for _, f := range []string{"static/relais.css", "gabarits/base.html", "gabarits/nu.html"} {
		var fsys fs.ReadFileFS = statique.FS
		if strings.HasPrefix(f, "gabarits/") {
			fsys = gabarits
		}
		b, err := fsys.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "http://") || strings.Contains(string(b), "https://") {
			t.Errorf("%s charge une ressource externe", f)
		}
	}
}

// TestHiddenGagne: the hidden attribute also hides a .btn (display:inline-block),
// without terminal.js having to force style.display.
func TestHiddenGagne(t *testing.T) {
	css, err := statique.FS.ReadFile("static/relais.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), "[hidden]{display:none!important}") {
		t.Error("relais.css sans [hidden]{display:none!important}")
	}
	js, err := statique.FS.ReadFile("static/js/terminal.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "style.display") {
		t.Error("terminal.js contourne encore hidden par style.display")
	}
}

// TestFragment: a named template of a page, rendered alone in the
// request's language, its values escaped.
func TestFragment(t *testing.T) {
	g := Analyser(fstest.MapFS{"g/p.html": {Data: []byte(`{{define "morceau"}}<b>{{.}}</b> {{t "ui.nav.devices"}}{{end}}`)}}, "g/*.html")
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(i18n.AvecLangue(r.Context(), "fr"))
	h, err := Fragment(r, g, "p", "morceau", `<img src=x>`)
	if err != nil || string(h) != `<b>&lt;img src=x&gt;</b> Boîtiers` {
		t.Fatalf("%q %v", h, err)
	}
	if _, err := Fragment(r, g, "absente", "morceau", nil); err == nil {
		t.Fatal("page absente")
	}
}

// TestFavicon: every page declares the icon served by the hub (same
// origin, allowed by the CSP).
func TestFavicon(t *testing.T) {
	html := rendre(t, nil, "connexion", Page{})
	if !strings.Contains(html, `<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`) {
		t.Fatal("icône non déclarée")
	}
}
