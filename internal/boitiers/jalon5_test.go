package boitiers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/publication"
)

// TestFicheOngletScripts: the sheet leads to the box's scripts (page
// served by internal/executions) for whoever sees its site, whatever the
// agent (the page itself says whether the agent serves scripts).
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
	if !strings.Contains(html, `href="/devices/4/scripts"`) || !strings.Contains(html, `href="/devices/4/tools"`) {
		t.Errorf("fiche, agent 0.4.0 :\n%s", html)
	}
}

// TestFicheAgentSansScripts (QA 0.5.0): the "to update" badge of an agent
// older than 0.5.0 says the scripts are missing; before 0.4.0, that the
// shell and the tools are missing.
func TestFicheAgentSansScripts(t *testing.T) {
	d, mux := parc(t)
	badge := `<span class="badge up" title="En 0.5.0 : scripts indisponibles">à mettre à jour</span>`
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.4.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, badge) {
		t.Errorf("agent 0.4.0 : badge absent\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, badge) || !strings.Contains(html, "En 0.4.0") {
		t.Errorf("agent 0.3.1 : badges\n%s", html)
	}
}

// TestFicheConfiance: the sheet says whether the box recognises the hub's
// publishing key, or has refused it (to accept on site).
func TestFicheConfiance(t *testing.T) {
	d, mux := parc(t)
	if html := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, "Signature <b>—</b>") {
		t.Errorf("fiche sans signature :\n%s", html)
	}
	d.DB.Exec(`INSERT INTO cles_publication (id, publique, cree_le) VALUES ('fedcba9876543210', 'AAAA', 1)`)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.1', confiance = '{"cles":["0123456789abcdef"],"refusee":"fedcba9876543210"}' WHERE id = 4`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `Signature <b class="ko">refusée · <span class="mono">fedcba9876543210</span></b>`) {
		t.Errorf("refus absent :\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET confiance = '{"cles":["fedcba9876543210"],"refusee":""}' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, "Signature <b>reconnue</b>") {
		t.Errorf("clé reconnue absente :\n%s", html)
	}
}

// TestFicheIsolementReseau (red team J5): the box announces that its
// kernel does not close the tunnel to scripts; the sheet shows it,
// discreetly.
func TestFicheIsolementReseau(t *testing.T) {
	d, mux := parc(t)
	publication.Register(http.NewServeMux(), d)
	if html := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "Isolement réseau des scripts non garanti") {
		t.Fatal("badge sans signalement")
	}
	agents := d.Agents.(*apptest.FauxAgents)
	agents.Connecter(4)
	m, _ := agentproto.Nouveau(agentproto.TErreur, agentproto.Erreur{Ref: agentproto.RefScriptsReseau, Message: "noyau 5.4"})
	agents.Recevoir(4, m)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `<span class="badge ko" title="noyau 5.4">Isolement réseau des scripts non garanti</span>`) {
		t.Errorf("badge absent :\n%s", html)
	}
}
