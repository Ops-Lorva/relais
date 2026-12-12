package ui

import (
	"database/sql"
	"html/template"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// horlogeFixe freezes the time at 02/12/2026 18:00:00 in Paris for the duration of the test.
func horlogeFixe(t *testing.T) time.Time {
	t.Helper()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	ref := time.Date(2026, 12, 2, 18, 0, 0, 0, paris)
	ancienM, ancienF := maintenant, fuseau
	maintenant = func() time.Time { return ref }
	fuseau = func() *time.Location { return paris }
	t.Cleanup(func() { maintenant, fuseau = ancienM, ancienF })
	return ref
}

func TestDepuis(t *testing.T) {
	ref := horlogeFixe(t)
	paris := ref.Location()
	cas := []struct {
		v    any
		veut string
	}{
		{ref.Add(-2 * time.Second).Unix(), "à l'instant"},
		{ref.Add(-4 * time.Second).Unix(), "il y a 4 s"},
		{ref.Add(-5 * time.Minute).Unix(), "il y a 5 min"},
		{ref.Add(-2 * time.Hour).Unix(), "il y a 2 h"},
		{time.Date(2026, 12, 1, 17, 2, 0, 0, paris).Unix(), "hier 17:02"},
		{time.Date(2026, 11, 24, 10, 15, 0, 0, paris).Unix(), "24/11 10:15"},
		{time.Date(2025, 11, 24, 10, 15, 0, 0, paris).Unix(), "24/11/2025 10:15"},
		{int64(0), "jamais"},
		{0, "jamais"},
		{(*int64)(nil), "jamais"},
		{sql.NullInt64{}, "jamais"},
		{sql.NullInt64{Int64: ref.Add(-4 * time.Second).Unix(), Valid: true}, "il y a 4 s"},
		{ref.Add(-4 * time.Second), "il y a 4 s"},
	}
	for _, c := range cas {
		if got := depuis("fr", c.v); got != c.veut {
			t.Errorf("depuis(%v) = %q, veut %q", c.v, got, c.veut)
		}
	}
}

func TestDepuisTraduit(t *testing.T) {
	ref := horlogeFixe(t)
	hier := time.Date(2026, 12, 1, 17, 2, 0, 0, ref.Location()).Unix()
	cas := []struct {
		langue string
		v      any
		veut   string
	}{
		{"en", ref.Add(-2 * time.Second).Unix(), "just now"},
		{"en", ref.Add(-4 * time.Second).Unix(), "4 s ago"},
		{"en", ref.Add(-5 * time.Minute).Unix(), "5 min ago"},
		{"en", ref.Add(-2 * time.Hour).Unix(), "2 h ago"},
		{"en", hier, "yesterday 17:02"},
		{"en", int64(0), "never"},
		{"es", ref.Add(-2 * time.Second).Unix(), "ahora mismo"},
		{"es", ref.Add(-4 * time.Second).Unix(), "hace 4 s"},
		{"es", ref.Add(-5 * time.Minute).Unix(), "hace 5 min"},
		{"es", ref.Add(-2 * time.Hour).Unix(), "hace 2 h"},
		{"es", hier, "ayer 17:02"},
		{"es", int64(0), "nunca"},
	}
	for _, c := range cas {
		if got := depuis(c.langue, c.v); got != c.veut {
			t.Errorf("depuis(%s, %v) = %q, veut %q", c.langue, c.v, got, c.veut)
		}
	}
}

func TestDate(t *testing.T) {
	ref := horlogeFixe(t)
	v := time.Date(2026, 12, 2, 9, 44, 0, 0, ref.Location()).Unix()
	if got := date(v); got != "02/12 09:44" {
		t.Errorf("date = %q", got)
	}
	// A UTC instant is displayed in the local time zone.
	if got := date(time.Date(2026, 12, 2, 8, 44, 0, 0, time.UTC).Unix()); got != "02/12 09:44" {
		t.Errorf("date UTC = %q", got)
	}
	if got := date(int64(0)); got != "—" {
		t.Errorf("date(0) = %q", got)
	}
}

// TestDeadline: a deadline carries its year, unlike date.
func TestDeadline(t *testing.T) {
	ref := horlogeFixe(t)
	v := time.Date(2027, 1, 2, 9, 44, 0, 0, ref.Location()).Unix()
	if got := deadline(v); got != "02/01/2027 09:44" {
		t.Errorf("deadline = %q", got)
	}
	if got := deadline(int64(0)); got != "—" {
		t.Errorf("deadline(0) = %q", got)
	}
}

func TestTaille(t *testing.T) {
	cas := []struct {
		v    any
		veut string
	}{
		{int64(536870912), "512 Mo"},
		{int64(1717986918), "1,6 Go"},
		{int64(12582912), "12 Mo"},
		{int64(900), "900 o"},
		{1536, "1,5 Ko"},
		{int64(0), "0 o"},
		{int64(1073741824), "1 Go"},
	}
	for _, c := range cas {
		if got := taille("fr", c.v); got != c.veut {
			t.Errorf("taille(%v) = %q, veut %q", c.v, got, c.veut)
		}
	}
}

func TestTailleTraduite(t *testing.T) {
	cas := []struct {
		langue string
		v      any
		veut   string
	}{
		{"en", int64(1717986918), "1.6 GB"},
		{"en", int64(536870912), "512 MB"},
		{"en", int64(900), "900 B"},
		{"en", 1536, "1.5 KB"},
		{"es", int64(1717986918), "1,6 GB"},
		{"es", int64(900), "900 B"},
		{"es", int64(1099511627776), "1 TB"},
	}
	for _, c := range cas {
		if got := taille(c.langue, c.v); got != c.veut {
			t.Errorf("taille(%s, %v) = %q, veut %q", c.langue, c.v, got, c.veut)
		}
	}
}

func TestCable(t *testing.T) {
	cas := map[string]string{"repond": "on", "muet": "idle", "absent": "none", "": "none"}
	for etat, veut := range cas {
		if got := cable(etat); got != veut {
			t.Errorf("cable(%q) = %q, veut %q", etat, got, veut)
		}
	}
}

func TestEstAdmin(t *testing.T) {
	if !estAdmin(&app.Utilisateur{Role: "admin"}) {
		t.Error("admin non reconnu")
	}
	if estAdmin(&app.Utilisateur{Role: "technicien", Droits: droits.Technicien()}) || estAdmin(nil) {
		t.Error("technicien ou anonyme vu admin")
	}
}

func TestAvecEncode(t *testing.T) {
	base, _ := url.Parse("/devices?f=on&site=2")
	charges := []string{
		`"><img src=x onerror=alert(1)>`,
		`'><svg onload=alert(1)>`,
		`javascript:alert(1)`,
	}
	for _, c := range charges {
		got, err := avec(base, "sel", c)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got, "/devices?") {
			t.Errorf("avec(%q) = %q : chemin perdu", c, got)
		}
		if strings.ContainsAny(got, `"'<> `) || strings.Contains(got, "javascript:") {
			t.Errorf("avec(%q) = %q : valeur non encodée", c, got)
		}
		u, _ := url.Parse(got)
		if u.Query().Get("sel") != c || u.Query().Get("f") != "on" || u.Query().Get("site") != "2" {
			t.Errorf("avec(%q) = %q : paramètres perdus", c, got)
		}
	}
	// Rendered in a template, the address stays a safe attribute.
	g := template.Must(template.New("").Funcs(fonctions("fr")).Parse(`<a href="{{avec .U "sel" .V}}">x</a>`))
	var b strings.Builder
	if err := g.Execute(&b, map[string]any{"U": base, "V": charges[0]}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "<img") || strings.Count(b.String(), `"`) != 2 {
		t.Errorf("rendu = %s", b.String())
	}
}

func TestAvecRetireEtChemin(t *testing.T) {
	base, _ := url.Parse("/devices?f=on&sel=3")
	if got, _ := avec(base, "sel", ""); got != "/devices?f=on" {
		t.Errorf("valeur vide = %q, veut /devices?f=on", got)
	}
	if got, _ := avec(base, "sel", nil, "f", nil); got != "/devices" {
		t.Errorf("tout retiré = %q, veut /devices", got)
	}
	if got, _ := avec(base, "site", int64(4)); got != "/devices?f=on&sel=3&site=4" {
		t.Errorf("entier = %q", got)
	}
	// A path that would leave the hub (//hôte, \hôte) falls back to /.
	for _, p := range []string{"//exemple.test/x", `/\exemple.test`, "exemple.test"} {
		u := &url.URL{Path: p}
		if got, _ := avec(u, "f", "on"); got != "/?f=on" {
			t.Errorf("chemin %q = %q, veut /?f=on", p, got)
		}
	}
	if got, _ := avec(nil, "f", "on"); got != "/?f=on" {
		t.Errorf("sans adresse = %q", got)
	}
}

func TestAvecListeBlanche(t *testing.T) {
	base, _ := url.Parse("/devices?f=on&inconnu=1&redirect=//exemple.test")
	got, err := avec(base, "sel", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/devices?f=on&sel=2" {
		t.Errorf("paramètres hors liste gardés : %q", got)
	}
	if _, err := avec(base, "redirect", "x"); err == nil {
		t.Error("nom hors liste accepté")
	}
	if _, err := avec(base, "sel"); err == nil {
		t.Error("paire incomplète acceptée")
	}
}

// TestEmpreinteCourte: beginning, "…", last five characters; a short
// fingerprint stays whole.
func TestEmpreinteCourte(t *testing.T) {
	for e, attendu := range map[string]string{
		"SHA256:RMIffPnaTdvXq0Lk2s9Hh3uYvB1wPz8aE4fJcZc4MQ": "SHA256:RMIffPnaTdv…Zc4MQ",
		"SHA256:court": "SHA256:court",
		"":             "",
	} {
		if v := empreinteCourte(e); v != attendu {
			t.Errorf("%q : %q, attendu %q", e, v, attendu)
		}
	}
}

// TestGabaritEmpreinte: the short fingerprint on screen, whole in title
// and copied on click; base loads copier.js.
func TestGabaritEmpreinte(t *testing.T) {
	g := Analyser(fstest.MapFS{"gabarits/e.html": {Data: []byte(`{{define "contenu"}}{{template "empreinte" .Donnees}}{{end}}`)}}, "gabarits/*.html")
	w := httptest.NewRecorder()
	Afficher(w, httptest.NewRequest("GET", "/", nil), g, "e", Page{Donnees: "SHA256:RMIffPnaTdvXq0Lk2s9Hh3uYvB1wPz8aE4fJcZc4MQ"})
	corps := w.Body.String()
	for _, m := range []string{`<button type="button" class="empr mono" title="SHA256:RMIffPnaTdvXq0Lk2s9Hh3uYvB1wPz8aE4fJcZc4MQ" data-copier="SHA256:RMIffPnaTdvXq0Lk2s9Hh3uYvB1wPz8aE4fJcZc4MQ">SHA256:RMIffPnaTdv…Zc4MQ</button>`,
		`<script src="/static/js/copier.js"></script>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("sans %q :\n%s", m, corps)
		}
	}
}
