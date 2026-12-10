package boitiers

import (
	"net/url"
	"strings"
	"testing"
)

// TestAjouterBoitierRefait: the add page follows the redone sheet —
// breadcrumb, two cards (name and site; pairing code and issued codes).
func TestAjouterBoitierRefait(t *testing.T) {
	_, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	for _, m := range []string{`class="crumb"><a href="/devices">`, `<h1>Ajouter un boîtier</h1>`, `class="grid2"`, `class="form1"`,
		`<select class="sel" name="site_id"`, `<input class="in" type="text" name="nom"`, "Codes émis", `<div class="empty">—</div>`} {
		if !strings.Contains(html, m) {
			t.Errorf("manque %q", m)
		}
	}
	html = faire(t, mux, admin, "POST", "/devices/new", url.Values{"nom": {"Relais-07"}, "site_id": {"1"}}).Body.String()
	for _, m := range []string{`class="code"`, `class="term"`, `class="rows"`, "Relais-07 · Clinique Nord"} {
		if !strings.Contains(html, m) {
			t.Errorf("après génération : manque %q", m)
		}
	}
}

// TestAjouterAuBureau: the add page offers the default site, preselected,
// without "Sans site"; a code issued without a chosen site targets the
// default site.
func TestAjouterAuBureau(t *testing.T) {
	d, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	if !strings.Contains(html, `<option value="9" selected>Bureau</option>`) || strings.Contains(html, `<option value="">`) {
		t.Errorf("choix du site :\n%s", html)
	}
	for _, v := range []url.Values{{"nom": {"Relais-08"}}, {"nom": {"Relais-09"}, "site_id": {""}}} {
		if w := faire(t, mux, admin, "POST", "/devices/new", v); w.Code != 200 || !strings.Contains(w.Body.String(), `class="code"`) {
			t.Fatalf("%v : %d", v, w.Code)
		}
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM codes_appairage WHERE nom IN ('Relais-08', 'Relais-09') AND site_id = 9`).Scan(&n)
	if n != 2 {
		t.Errorf("codes au site par défaut : %d", n)
	}
}

// TestFicheSansChoixSansSite: the choice of a box's site no longer offers
// "Sans site"; at the Bureau, "Prêt à partir" says which site to choose.
func TestFicheSansChoixSansSite(t *testing.T) {
	_, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/3", nil).Body.String()
	// The site's select only: the AI access fields have their own "none".
	_, choix, _ := strings.Cut(html, `name="site_id"`)
	choix, _, _ = strings.Cut(choix, "</select>")
	if !strings.Contains(choix, `<option value="9" selected>Bureau</option>`) || strings.Contains(choix, `<option value="">`) {
		t.Errorf("choix du site :\n%s", html)
	}
	if !strings.Contains(html, `<div><span>Site</span><span>Bureau</span></div>`) {
		t.Errorf("prêt à partir, site :\n%s", html)
	}
}
