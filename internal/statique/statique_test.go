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

// jetons rend les variables CSS de chaque bloc de thème de css : clair
// (:root), sombre par préférence du système, sombre choisi.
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

// TestJetonsInchanges : la refonte reprend les jetons de la 0.6.1 sans en
// changer une valeur (on peut en ajouter).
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

// TestFavicon : l'icône est un SVG simple, servi comme tel, sans script
// ni ressource externe.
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

// TestForm1SelecteurEtCases : la colonne de .form1 (libellé au-dessus du
// champ) ne s'applique ni au champ de recherche du sélecteur de sites
// (loupe dans le champ, texte sur la même ligne) ni aux cases d'une liste
// .chk (case à gauche de son libellé), qui restent en ligne.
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

// TestOngletsSansDefilementVertical : la rangée d'onglets défile en
// largeur quand elle déborde, jamais en hauteur (hauteurs fractionnaires
// des onglets : un pixel de trop donnait une barre verticale à 1440).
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

// TestLoginColonneBornee : la colonne de la grille .login ne s'élargit pas
// au contenu sans retour à la ligne de sa boîte (rangée .subtabs de la page
// locale du boîtier) ; sinon la page déborde du téléphone et le bouton de
// déconnexion sort de l'écran.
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

// TestSousOngletsSansDefilementVertical : comme .tabs, la rangée .subtabs
// défile en largeur sur téléphone, jamais d'un pixel en hauteur.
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

// servir rend la réponse du Handler monté sur /static/ à une requête GET,
// avec ses en-têtes.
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

// TestAdresseVersionnee : Adresse rend une adresse qui porte l'empreinte
// des fichiers statiques ; servie en cache long et immuable. Les polices
// de la feuille, en url() relatives, héritent de cette adresse. Une
// empreinte qui n'est pas la courante (hub mis à jour) est servie sans
// cache long.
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

// TestRevalidation : sans empreinte dans l'adresse, un fichier se
// revalide à chaque requête (no-cache) et répond 304 tant qu'il n'a pas
// changé (ETag) : jamais un ancien fichier après une mise à jour.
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

// TestPolicesSansClignotement : les polices de l'interface attendent leur
// chargement (font-display: block) au lieu d'afficher une police de
// secours puis de sauter ; chaque pile qui nomme Barlow finit par une
// police sans empattements, dans la feuille comme dans les gabarits.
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
