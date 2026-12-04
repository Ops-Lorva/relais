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

// TestFicheAgentSansScripts (QA 0.5.0) : un agent antérieur à 0.5.0 porte
// sur la fiche un badge discret « Agent à mettre à jour » ; un agent
// antérieur à 0.4.0 garde le seul badge du jalon 4.
func TestFicheAgentSansScripts(t *testing.T) {
	d, mux := parc(t)
	badge := `<span class="badge" title="En 0.5.0 : scripts indisponibles">Agent à mettre à jour</span>`
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "Agent à mettre à jour") {
		t.Error("agent 0.5.0 : badge affiché")
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.4.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, badge) {
		t.Errorf("agent 0.4.0 : badge absent\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, badge) || !strings.Contains(html, "mettre à jour en 0.4.0") {
		t.Errorf("agent 0.3.1 : badges\n%s", html)
	}
}

// TestFicheConfiance : la fiche dit si le boîtier reconnaît la clé de
// publication du hub, ou l'a refusée (à accepter sur place).
func TestFicheConfiance(t *testing.T) {
	d, mux := parc(t)
	if html := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, "Clé de publication") {
		t.Errorf("fiche sans colonne confiance :\n%s", html)
	}
	d.DB.Exec(`INSERT INTO cles_publication (id, publique, cree_le) VALUES ('fedcba9876543210', 'AAAA', 1)`)
	d.DB.Exec(`UPDATE boitiers SET confiance = '{"cles":["0123456789abcdef"],"refusee":"fedcba9876543210"}' WHERE id = 4`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, "refusée, à accepter sur le boîtier") || !strings.Contains(html, "fedcba9876543210") {
		t.Errorf("refus absent :\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET confiance = '{"cles":["fedcba9876543210"],"refusee":""}' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, "reconnue") {
		t.Errorf("clé reconnue absente :\n%s", html)
	}
}

// TestFicheIsolementReseau (red team J5) : le boîtier annonce que son
// noyau ne ferme pas le tunnel aux scripts ; la fiche le montre, discret.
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
