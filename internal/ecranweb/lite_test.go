package ecranweb

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLiteBoxHasNoWebPage: the Web page of a lite box answers 409, even
// called directly; a full box keeps it.
func TestLiteBoxHasNoWebPage(t *testing.T) {
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0)`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, cree_le) VALUES
			(1, 'Relais-01', 1, '1.5.1', 0), (2, 'Serveur-02', 1, '1.5.1', 0)`,
		`UPDATE boitiers SET mode = 'lite' WHERE id = 2`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(1)
	fa.Connecter(2)
	fa.SetLite(2, agentproto.CapShell, agentproto.CapTCP)
	mux := http.NewServeMux()
	Register(mux, d)
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	obtenir := func(chemin string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", chemin, nil), admin), "en"))
		return w
	}

	if w := obtenir("/devices/1/web"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-web") {
		t.Fatalf("full box: %d", w.Code)
	}
	w := obtenir("/devices/2/web?url=http://192.0.2.1")
	if w.Code != http.StatusConflict {
		t.Fatalf("lite box: %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "data-web") {
		t.Errorf("lite box: web screen served:\n%s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Lite device: no web screen") {
		t.Errorf("lite box: refusal not said:\n%s", w.Body.String())
	}
	if w := obtenir("/devices/9/web"); w.Code != http.StatusNotFound {
		t.Errorf("unknown box: %d", w.Code)
	}
}
