package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// pagesTest imite le dossier gabarits/ d'un paquet de fonctionnalité.
var pagesTest = fstest.MapFS{
	"gabarits/liste.html": {Data: []byte(`{{define "titre"}}Boîtiers{{end}}` +
		`{{define "contenu"}}<h3>Boîtiers</h3><p id="d">{{.Donnees}}</p><p id="m">{{.Message}}</p>{{end}}`)},
	"gabarits/console.html": {Data: []byte(`{{define "contenu"}}<div class="term"></div>{{end}}` +
		`{{define "scripts"}}<script src="/static/js/terminal.js"></script>{{end}}`)},
	"gabarits/connexion.html": {Data: []byte(`{{define "contenu"}}<form class="box">{{.Message}}</form>{{end}}`)},
	"gabarits/reglages.html":  {Data: []byte(`{{define "contenu"}}{{template "onglets-reglages" "network"}}{{end}}`)},
	"gabarits/profil.html":    {Data: []byte(`{{define "contenu"}}{{template "onglets-profil" "security"}}{{end}}`)},
}

// rendre rend la page en français, langue des tests du jalon 1.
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

func avecBaie(t *testing.T, unites []Unite) {
	t.Helper()
	ancienne := Baie
	Baie = func(*http.Request) []Unite { return unites }
	t.Cleanup(func() { Baie = ancienne })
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

var libellesNav = []string{"Boîtiers", "Sites", "Opérations", "Bibliothèque", "Scripts", "Exécutions", "Sessions", "Journal", "Utilisateurs", "Réglages", "Mon profil"}

func TestBaseAfficheBaieEtNav(t *testing.T) {
	avecBaie(t, []Unite{
		{ID: 4, Nom: "Relais-04", Sous: "Clinique Nord", Ports: []string{"repond", "muet"}, Presence: "ok", Selection: true},
		{ID: 3, Nom: "Relais-03", Presence: "off"},
	})
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	html := rendre(t, admin, "liste", Page{Nav: "boitiers", Donnees: "x<y", Message: "Enregistré <ok>"})

	for _, m := range []string{"Relais-04", "Clinique Nord", `class="cab on"`, `class="cab idle"`,
		`class="cab none"`, `href="/devices/4"`, `class="unit sel"`, `class="dot ok"`, `class="dot off"`,
		`id="c-on"`, `id="c-none"`, "2 boîtiers", "<title>Boîtiers · Relais</title>",
		`<p id="d">x&lt;y</p>`, `<p id="m">Enregistré &lt;ok&gt;</p>`, `href="/static/relais.css"`, `src="/static/js/theme.js"`} {
		if !strings.Contains(html, m) {
			t.Errorf("page sans %q", m)
		}
	}
	nav := html[strings.Index(html, `class="nav"`):]
	dansLOrdre(t, nav, libellesNav...)
	if !strings.Contains(nav, `<a class="on" href="/devices"`) {
		t.Error("entrée active non marquée")
	}
	// Refonte 0.7 : plus d'inventaire ni de configurations dans le menu.
	for _, m := range []string{`href="/equipment"`, `href="/configs"`, "Équipements", "Configurations"} {
		if strings.Contains(nav, m) {
			t.Errorf("menu avec %q", m)
		}
	}
	dansLOrdre(t, nav, `href="/devices"`, `href="/sites"`, `href="/operations"`, `href="/library"`, `href="/scripts"`, `href="/executions"`, `href="/sessions"`,
		`href="/audit"`, `href="/users"`, `href="/settings"`, `href="/profile"`)

	tech := &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien"}
	html = rendre(t, tech, "liste", Page{Nav: "boitiers"})
	nav = html[strings.Index(html, `class="nav"`):]
	for _, m := range []string{"Journal", "Utilisateurs", "Réglages"} {
		if strings.Contains(nav, m) {
			t.Errorf("technicien voit %q", m)
		}
	}
	dansLOrdre(t, nav, "Boîtiers", "Sites", "Opérations", "Bibliothèque", "Scripts", "Exécutions", "Sessions", "Mon profil")
}

func TestBaseEnAnglaisEtEspagnol(t *testing.T) {
	avecBaie(t, []Unite{{ID: 4, Nom: "Relais-04"}, {ID: 3, Nom: "Relais-03"}})
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	cas := []struct {
		langue string
		mots   []string
	}{
		{"en", []string{`<html lang="en">`, "Fleet", "2 devices", "Devices", "Sites", "Operations", "Library", "Scripts", "Runs", "Sessions",
			"Audit log", "Users", "Settings", "My profile", "Sign out"}},
		{"es", []string{`<html lang="es">`, "Parque", "2 equipos", "Equipos", "Sitios", "Operaciones", "Biblioteca", "Scripts", "Ejecuciones", "Sesiones",
			"Registro", "Usuarios", "Ajustes", "Mi perfil", "Cerrar sesión"}},
		{"fr", []string{`<html lang="fr">`, "Parc", "2 boîtiers", "Boîtiers", "Mon profil", "Se déconnecter"}},
		// Sans langue dans le contexte : l'anglais.
		{"", []string{`<html lang="en">`, "2 devices", "My profile"}},
	}
	for _, c := range cas {
		dansLOrdre(t, rendreEn(t, c.langue, admin, "liste", Page{Nav: "boitiers"}), c.mots...)
	}
	avecBaie(t, []Unite{{ID: 4, Nom: "Relais-04"}})
	for langue, veut := range map[string]string{"fr": "1 boîtier<", "en": "1 device<", "es": "1 equipo<"} {
		if html := rendreEn(t, langue, admin, "liste", Page{}); !strings.Contains(html, veut) {
			t.Errorf("%s : baie sans %q", langue, veut)
		}
	}
}

func TestPageNueTraduite(t *testing.T) {
	html := rendreEn(t, "es", nil, "connexion", Page{Nu: true, Titre: "Acceso"})
	if !strings.Contains(html, `<html lang="es">`) {
		t.Error("page nue sans lang=es")
	}
}

func TestOnglets(t *testing.T) {
	avecBaie(t, nil)
	admin := &app.Utilisateur{Role: "admin"}
	html := rendre(t, admin, "reglages", Page{Nav: "reglages"})
	onglets := html[strings.Index(html, `class="subtabs"`):]
	dansLOrdre(t, onglets, `href="/settings">Général`, `class="on" href="/settings/network">Réseau`,
		`href="/settings/notifications">Notifications`, `href="/settings/sources">Sources`, `href="/settings/storage">Stockage`,
		`href="/settings/signing">Signature`)
	// Identifiants : dans la fiche du site depuis la 0.7, plus un réglage.
	if strings.Contains(onglets[:strings.Index(onglets, "</div>")], "/credentials") {
		t.Error("onglet Identifiants dans les réglages")
	}
	if strings.Count(onglets, `class="on"`) != 1 {
		t.Error("un seul onglet actif attendu")
	}
	html = rendreEn(t, "en", admin, "profil", Page{Nav: "profil"})
	onglets = html[strings.Index(html, `class="subtabs"`):]
	dansLOrdre(t, onglets, `href="/profile">Profile`, `class="on" href="/profile/security">Security`,
		`href="/profile/notifications">Notifications`)
	html = rendreEn(t, "es", admin, "reglages", Page{})
	dansLOrdre(t, html, "General", "Red", "Notificaciones", "Fuentes", "Firma")
}

func TestBaieVide(t *testing.T) {
	avecBaie(t, nil)
	html := rendre(t, &app.Utilisateur{Role: "admin"}, "liste", Page{})
	if !strings.Contains(html, "0 boîtier") || strings.Contains(html, `class="unit`) {
		t.Error("baie vide mal rendue")
	}
	Baie = nil
	rendre(t, &app.Utilisateur{Role: "admin"}, "liste", Page{})
}

func TestTitreParDefautEtScripts(t *testing.T) {
	avecBaie(t, nil)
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
	avecBaie(t, []Unite{{ID: 4, Nom: "Relais-04"}})
	html := rendre(t, nil, "connexion", Page{Nu: true, Titre: "Connexion", Message: "Identifiants refusés"})
	if strings.Contains(html, "rackcol") || strings.Contains(html, "Relais-04") {
		t.Error("page nue avec baie")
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

// TestClesRelevees : Analyser note les clés des {{t}} et {{tn}} littéraux,
// même imbriqués, pour TestClesUtiliseesConnues.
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

// TestStatiqueInchange : la feuille de style servie après son passage
// dans internal/statique est octet pour octet celle d'avant.
func TestStatiqueInchange(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/static/", Statique())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/static/relais.css", nil))
	somme := sha256.Sum256(w.Body.Bytes())
	if w.Code != http.StatusOK || hex.EncodeToString(somme[:]) != "97383c96d69a2af0177938b650ae4fa7b0e6eff01e388fedea5f551b79bdbd76" {
		t.Fatalf("code %d, empreinte %x", w.Code, somme)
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

// TestCSSSansRessourceExterne : aucune police ni feuille chargée hors du hub.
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

// TestHiddenGagne : l'attribut hidden masque aussi un .btn (display:inline-block),
// sans que terminal.js ait à forcer style.display.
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
