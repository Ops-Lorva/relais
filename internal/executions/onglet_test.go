package executions

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// fr rend le code et le corps de GET chemin pour u, en français.
func (b *banc) fr(u *app.Utilisateur, chemin string) (int, string) {
	w := servir(b.hub(u), apptest.EnLangue(httptest.NewRequest(http.MethodGet, chemin, nil), "fr"))
	return w.Code, w.Body.String()
}

// TestOngletScripts : l'onglet Scripts de la fiche lance un script sur
// une connexion (choisie par c, lien vers le panneau du terminal), montre
// les opérations préparées du boîtier et ses exécutions récentes.
func TestOngletScripts(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous()
	demain := time.Now().Add(24 * time.Hour).Unix()
	for _, q := range []string{
		`INSERT INTO operations (id, boitier_id, site_id, connexion, script_id, titre, preparee_par, preparee_le, jusqua) VALUES (5, 1, 1, 'console:console1', 12, 'Mise à jour du cœur', 1, 0, ` + itoa(demain) + `)`,
		`INSERT INTO operations (id, boitier_id, site_id, connexion, script_id, titre, preparee_par, preparee_le, jusqua, annulee_le) VALUES (6, 1, 1, 'console:console1', 12, 'Annulée', 1, 0, ` + itoa(demain) + `, 1)`,
		`INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, connexion, lance_par, origine, etat, debut) VALUES ('ex-1', 1, 1, 11, 'sauvegarde', '1', 'console:console1', 1, 'hub', 'ok', 100)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	code, corps := b.fr(lea, "/devices/1/scripts")
	if code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	for _, m := range []string{`class="tabs"`, `aria-current="page">Scripts`, `class="tape">Relais-01`,
		`name="c"`, `data-soumettre`, `<option value="console1" selected>`, `<option value="ssh:192.0.2.2">`,
		`href="/devices/1/terminal?c=console1&amp;s=11&amp;side=form"`,
		`href="/operations/5"`, "Mise à jour du cœur", `href="/operations/new?boitier=1"`, `href="/operations?device=1"`,
		`data-href="/executions/ex-1"`, `href="/executions?device=1"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	if strings.Contains(corps, "Annulée") || strings.Contains(corps, `side=form&amp;s=10"`) {
		t.Error("opération annulée ou script sans connexion proposé sur une console")
	}
	// Sur le shell : les scripts sans connexion.
	_, corps = b.fr(lea, "/devices/1/scripts?c=shell")
	if !strings.Contains(corps, `href="/devices/1/terminal?c=shell&amp;s=10&amp;side=form"`) || strings.Contains(corps, `s=11&amp;side=form`) {
		t.Error("scripts du shell")
	}
	// c hostile : ignoré.
	if code, corps := b.fr(lea, `/devices/1/scripts?c=%22%3E%3Cimg%20src%3Dx%3E`); code != http.StatusOK || strings.Contains(corps, "<img") || strings.Contains(corps, "&lt;img") {
		t.Error("c hostile")
	}
	// Autre site : 404.
	if code, _ := b.fr(marc, "/devices/1/scripts"); code != http.StatusNotFound {
		t.Errorf("autre site : %d", code)
	}
}
