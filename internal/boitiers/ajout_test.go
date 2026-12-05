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
