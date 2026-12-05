package outils

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestOngletOutils : l'onglet Outils de la fiche montre un outil à la
// fois, choisi par ?t= dans un sélecteur segmenté (ping par défaut, valeur
// inconnue ignorée), puis les derniers résultats du boîtier.
func TestOngletOutils(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "ping", url.Values{"saisie": {"198.51.100.7"}, "nombre": {"4"}})
	page := func(u string) string {
		w := servir(b.hub(lea), apptest.EnLangue(httptest.NewRequest("GET", u, nil), "fr"))
		if w.Code != http.StatusOK {
			t.Fatalf("%s : %d", u, w.Code)
		}
		return w.Body.String()
	}
	corps := page("/devices/1/tools")
	for _, m := range []string{`class="tabs"`, `aria-current="page">Outils`, `class="tape">Relais-01`, `class="seg"`,
		`href="/devices/1/tools?t=ping" aria-pressed="true"`, `href="/devices/1/tools?t=capture" aria-pressed="false"`,
		`action="/devices/1/tools/ping"`, `data-href="/devices/1/tools/runs/` + id + `"`, "198.51.100.7"} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	if strings.Contains(corps, `action="/devices/1/tools/capture"`) {
		t.Error("plusieurs outils à la fois")
	}
	corps = page("/devices/1/tools?t=capture")
	if !strings.Contains(corps, `action="/devices/1/tools/capture"`) || !strings.Contains(corps, "data-elevation") || strings.Contains(corps, `action="/devices/1/tools/ping"`) {
		t.Error("capture")
	}
	for _, x := range []string{`"><img src=x>`, "javascript:alert(1)", "shell"} {
		corps = page("/devices/1/tools?t=" + url.QueryEscape(x))
		if !strings.Contains(corps, `action="/devices/1/tools/ping"`) || strings.Contains(corps, "img src") || strings.Contains(corps, "javascript:") {
			t.Errorf("t=%q", x)
		}
	}
	// Le résultat d'un outil reste dans l'onglet.
	if corps = page("/devices/1/tools/runs/" + id); !strings.Contains(corps, `aria-current="page">Outils`) {
		t.Error("résultat hors de l'onglet")
	}
}
