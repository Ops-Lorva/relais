package boitiers

import (
	"net/url"
	"strings"
	"testing"
)

// TestAjouterBoitierRefait : la page d'ajout suit la fiche refaite — fil
// d'Ariane, deux cartes (nom et site ; code d'appairage et codes émis).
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

// TestAjouterAuBureau : la page d'ajout propose le site par défaut,
// présélectionné, sans « Sans site » ; un code émis sans site choisi
// vise le site par défaut.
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

// TestFicheSansChoixSansSite : le choix du site d'un boîtier n'offre plus
// « Sans site » ; au Bureau, « Prêt à partir » dit le site à choisir.
func TestFicheSansChoixSansSite(t *testing.T) {
	_, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/3", nil).Body.String()
	if !strings.Contains(html, `<option value="9" selected>Bureau</option>`) || strings.Contains(html, `<option value="">`) {
		t.Errorf("choix du site :\n%s", html)
	}
	if !strings.Contains(html, `<div><span>Site</span><span>Bureau</span></div>`) {
		t.Errorf("prêt à partir, site :\n%s", html)
	}
}
