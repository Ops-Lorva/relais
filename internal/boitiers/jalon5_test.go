package boitiers

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

// TestFicheOngletScripts : la fiche mène aux scripts du boîtier (page
// servie par internal/executions) pour qui voit son site ; un agent
// antérieur à 0.5.0 ne sert pas les scripts, l'onglet n'est pas proposé.
func TestFicheOngletScripts(t *testing.T) {
	d, mux := parc(t)
	for _, u := range []*app.Utilisateur{admin, lea, marcNord} {
		html := faire(t, mux, u, "GET", "/devices/4", nil).Body.String()
		for _, m := range []string{`href="/devices/4/scripts"`, ">Scripts<"} {
			if !strings.Contains(html, m) {
				t.Errorf("%s : fiche sans %q", u.Nom, m)
			}
		}
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.4.0' WHERE id = 4`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if strings.Contains(html, `href="/devices/4/scripts"`) || !strings.Contains(html, `href="/devices/4/tools"`) {
		t.Errorf("fiche, agent 0.4.0 :\n%s", html)
	}
}
