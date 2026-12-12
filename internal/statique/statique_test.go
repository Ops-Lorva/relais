package statique

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFS(t *testing.T) {
	if _, err := FS.ReadFile("static/relais.css"); err != nil {
		t.Fatal(err)
	}
}

func TestHandlerSansListe(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/static/", Handler())
	for chemin, code := range map[string]int{"/static/relais.css": 200, "/static/": 404, "/static/js/": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != code {
			t.Errorf("%s : code %d, attendu %d", chemin, w.Code, code)
		}
		if code == 404 && strings.Contains(w.Body.String(), ".js") {
			t.Errorf("%s : liste des fichiers affichée", chemin)
		}
	}
}

// jetons returns the CSS variables of each theme block of css: light
// (:root), dark by system preference, dark chosen.
func jetons(t *testing.T, css string) [3]map[string]string {
	t.Helper()
	var blocs [3]map[string]string
	for i, debut := range []string{":root{", `:root:not([data-theme="light"]){`, `:root[data-theme="dark"]{`} {
		j := strings.Index(css, debut)
		if j < 0 {
			t.Fatalf("bloc %q absent", debut)
		}
		corps := css[j+len(debut):]
		corps = corps[:strings.Index(corps, "}")]
		blocs[i] = map[string]string{}
		for _, decl := range strings.Split(corps, ";") {
			nom, val, ok := strings.Cut(strings.TrimSpace(decl), ":")
			if ok && strings.HasPrefix(nom, "--") {
				blocs[i][nom] = strings.TrimSpace(val)
			}
		}
	}
	return blocs
}

// TestJetonsInchanges: the redesign takes over the 0.6.1 tokens without
// changing any value (some can be added).
func TestJetonsInchanges(t *testing.T) {
	sombre := `--bg:#12181D; --paper:#1C252C; --sunk:#151C22; --ink:#E6ECEF; --muted:#93A3AE; --line:#2E3A43;
  --rack:#0E1418; --rack-2:#18222A; --rack-line:#26323B; --rack-ink:#DCE4E9; --rack-muted:#8394A0;
  --cable:#4CA8E0; --cable-ink:#06131C; --ok:#35BF6E; --warn:#F0B33A; --ko:#E86262; --tape:#E9C935; --tape-ink:#111;
  --term:#0A0F12; --term-ink:#C9D6DF;
  --ko-bg:#3A1F22; --sig-bg:#173826; --sig-ink:#8EE0B0; --loc-bg:#3A2F14; --loc-ink:#F2CF7C;
  --add:#173826; --del:#3A1F22;}`
	reference := `:root{
  --bg:#EEF1F2; --paper:#FFFFFF; --sunk:#EEF1F2; --ink:#1A2228; --muted:#5E6B75; --line:#D5DBDF;
  --rack:#26313A; --rack-2:#303D48; --rack-line:#3E4C58; --rack-ink:#E3E9ED; --rack-muted:#9FB0BC;
  --cable:#2F8FCC; --cable-ink:#FFFFFF; --ok:#23A55A; --warn:#E3A21A; --ko:#D24545; --tape:#F4D23C; --tape-ink:#111;
  --term:#0F1418; --term-ink:#C9D6DF;
  --ko-bg:#FCEDED; --sig-bg:#E2F3E9; --sig-ink:#17663A; --loc-bg:#FBF0D6; --loc-ink:#7A5500;
  --add:#E3F4E8; --del:#FBE6E6;}
:root:not([data-theme="light"]){` + sombre + `
:root[data-theme="dark"]{` + sombre
	css, err := FS.ReadFile("static/relais.css")
	if err != nil {
		t.Fatal(err)
	}
	veut, a := jetons(t, reference), jetons(t, string(css))
	for i := range veut {
		if len(veut[i]) < 27 {
			t.Fatalf("référence %d : %d jetons", i, len(veut[i]))
		}
		for nom, val := range veut[i] {
			if a[i][nom] != val {
				t.Errorf("bloc %d : %s = %q, attendu %q", i, nom, a[i][nom], val)
			}
		}
	}
	if a[0]["--hover"] == "" || a[1]["--hover"] == "" || a[2]["--hover"] == "" {
		t.Error("jeton --hover de la refonte absent")
	}
}

// TestFavicon: the icon is a simple SVG, served as such, without a script
// or an external resource.
func TestFavicon(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/static/", Handler())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/static/favicon.svg", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("code %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	svg := w.Body.String()
	if !strings.HasPrefix(svg, "<svg ") || strings.Contains(svg, "<script") || strings.Contains(svg, "href") || len(svg) > 1024 {
		t.Fatalf("icône :\n%s", svg)
	}
}

// TestForm1SelecteurEtCases: the .form1 column (label above the field)
// applies neither to the site selector's search field (magnifier in the
// field, text on the same line) nor to the checkboxes of a .chk list
// (checkbox left of its label), which stay inline.
func TestForm1SelecteurEtCases(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	s := string(css)
	colonne := strings.Index(s, ".form1 label{")
	if colonne < 0 {
		t.Fatal("règle .form1 label absente")
	}
	for _, regle := range []string{".form1 label.search{", ".form1 .chk label{"} {
		i := strings.Index(s, regle)
		if i < 0 {
			t.Fatalf("règle %q absente", regle)
		}
		if i < colonne {
			t.Fatalf("règle %q avant .form1 label", regle)
		}
		if corps := s[i : i+strings.Index(s[i:], "}")]; !strings.Contains(corps, "flex-direction:row") || !strings.Contains(corps, "align-items:center") {
			t.Fatalf("règle %q : %s", regle, corps)
		}
	}
}

// TestOngletsSansDefilementVertical: the tab row scrolls horizontally when
// it overflows, never vertically (fractional heights of the tabs: one
// pixel too many gave a vertical bar at 1440).
func TestOngletsSansDefilementVertical(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	s := string(css)
	i := strings.Index(s, "\n.tabs{")
	if i < 0 {
		t.Fatal("règle .tabs absente")
	}
	corps := s[i : i+strings.Index(s[i:], "}")]
	if !strings.Contains(corps, "overflow-x:auto") || !strings.Contains(corps, "overflow-y:hidden") {
		t.Fatalf("règle .tabs : %s", corps)
	}
}

// TestLoginColonneBornee: the column of the .login grid does not widen to
// the non-wrapping content of its box (.subtabs row of the box's local
// page); otherwise the page overflows the phone and the logout button goes
// off screen.
func TestLoginColonneBornee(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	s := string(css)
	i := strings.Index(s, ":is(.nu,dialog:not(.dlg)) .login{")
	if i < 0 {
		t.Fatal("règle .login absente")
	}
	if corps := s[i : i+strings.Index(s[i:], "}")]; !strings.Contains(corps, "grid-template-columns:minmax(0,1fr)") {
		t.Fatalf("règle .login : %s", corps)
	}
}

// TestSousOngletsSansDefilementVertical: like .tabs, the .subtabs row
// scrolls horizontally on a phone, never by one pixel vertically.
func TestSousOngletsSansDefilementVertical(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	s := string(css)
	i := strings.Index(s, ":is(.nu,dialog:not(.dlg)) .subtabs{")
	if i < 0 {
		t.Fatal("règle .subtabs absente")
	}
	if corps := s[i : i+strings.Index(s[i:], "}")]; !strings.Contains(corps, "overflow-x:auto") || !strings.Contains(corps, "overflow-y:hidden") {
		t.Fatalf("règle .subtabs : %s", corps)
	}
}

// servir returns the response of the Handler mounted on /static/ to a GET
// request, with its headers.
func servir(t *testing.T, chemin string, entetes map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/static/", Handler())
	r := httptest.NewRequest("GET", chemin, nil)
	for k, v := range entetes {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// TestAdresseVersionnee: Adresse returns an address that carries the hash
// of the static files; served with a long and immutable cache. The fonts
// of the sheet, in relative url()s, inherit this address. A hash that is
// not the current one (hub updated) is served without a long cache.
func TestAdresseVersionnee(t *testing.T) {
	a := Adresse("relais.css")
	if !strings.HasPrefix(a, "/static/v/"+Version()+"/") || !strings.HasSuffix(a, "/relais.css") || len(Version()) < 12 {
		t.Fatalf("adresse %q, version %q", a, Version())
	}
	for _, chemin := range []string{a, Adresse("fonts/barlow-latin-400-normal.woff2")} {
		w := servir(t, chemin, nil)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("%s : %d %q", chemin, w.Code, w.Header().Get("Cache-Control"))
		}
	}
	if ct := servir(t, Adresse("fonts/barlow-latin-400-normal.woff2"), nil).Header().Get("Content-Type"); ct != "font/woff2" {
		t.Errorf("type de la police : %q", ct)
	}
	w := servir(t, "/static/v/000000000000/relais.css", nil)
	if w.Code != 200 || strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("ancienne empreinte : %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	for _, chemin := range []string{"/static/v/" + Version() + "/", "/static/v/" + Version() + "/js/", "/static/v/", "/static/v/x/../relais.css"} {
		if w := servir(t, chemin, nil); w.Code == 200 {
			t.Errorf("%s : 200", chemin)
		}
	}
}

// TestRevalidation: without a hash in the address, a file is revalidated
// at each request (no-cache) and answers 304 as long as it has not changed
// (ETag): never an old file after an update.
func TestRevalidation(t *testing.T) {
	w := servir(t, "/static/js/theme.js", nil)
	etag := w.Header().Get("ETag")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("%d %q %q", w.Code, w.Header().Get("Cache-Control"), etag)
	}
	if w := servir(t, "/static/js/theme.js", map[string]string{"If-None-Match": etag}); w.Code != http.StatusNotModified {
		t.Errorf("revalidation : %d", w.Code)
	}
}

// TestPolicesSansClignotement: the interface's fonts wait for their
// loading (font-display: block) instead of showing a fallback font then
// jumping; each stack that names Barlow ends with a sans-serif font, in
// the sheet as in the templates.
func TestPolicesSansClignotement(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	for _, l := range strings.Split(string(css), "\n") {
		if strings.HasPrefix(l, "@font-face") && strings.Contains(l, "Barlow") && !strings.Contains(l, "font-display:block") {
			t.Errorf("@font-face sans font-display:block : %s", l)
		}
	}
	if !strings.Contains(string(css), `--sans:Barlow,system-ui,-apple-system,"Segoe UI",Roboto,Arial,sans-serif;`) ||
		!strings.Contains(string(css), `body{font:400 14px/1.45 var(--sans);`) {
		t.Error("pile --sans absente ou inutilisée")
	}
	pile := regexp.MustCompile(`font(?:-family)?:[^;}<>]*?Barlow[^;}<>]*`)
	err := filepath.WalkDir("..", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() && strings.HasPrefix(e.Name(), "_") {
			if err == nil {
				return filepath.SkipDir
			}
			return err
		}
		if e.IsDir() || !(strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".html")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "@font-face") {
				continue
			}
			for _, m := range pile.FindAllString(l, -1) {
				if !strings.HasSuffix(strings.TrimRight(m, ` "'`), "sans-serif") {
					t.Errorf("%s : pile sans repli sans empattements : %s", p, m)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestFormLabelWraps: a .form label that wraps keeps its lines close
// (line height of text, not of a 34px field); a one-line label stays as
// tall as the field beside it (18 + 2×8 = 34), and the dialog and public
// forms take the padding off with the line height.
func TestFormLabelWraps(t *testing.T) {
	css, _ := FS.ReadFile("static/relais.css")
	s := string(css)
	regle := func(sel string) string {
		i := strings.Index(s, "\n"+sel+"{")
		if i < 0 {
			t.Fatalf("règle %q absente", sel)
		}
		i++
		return s[i : i+strings.Index(s[i:], "}")]
	}
	if r := regle(".form>label"); !strings.Contains(r, "line-height:18px") || !strings.Contains(r, "padding:8px 0") {
		t.Errorf(".form>label : %s", r)
	}
	if strings.Contains(s, ".form>label,.form>span:not(.grp){line-height:34px}") {
		t.Error("le libellé garde la hauteur de ligne d'un champ")
	}
	if r := regle(":is(.nu,dialog:not(.dlg)) .form>label"); !strings.Contains(r, "padding:0") {
		t.Errorf("fenêtre : %s", r)
	}
}
