package docsite

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// scheduleBench adds to the hub a /24 network of site 1 and boxes: 1 full
// and 3 lite without the scan on site 1, 2 on site 2, 4 revoked; and Ines,
// of a group that may run the tools but not document.
func scheduleBench(t *testing.T) (*app.Deps, func(methode, chemin string, f url.Values, qui string) *httptest.ResponseRecorder) {
	t.Helper()
	d, send := hub(t)
	for _, q := range []string{
		`INSERT INTO site_reseaux (id, site_id, nom, sous_reseau, cree_le, modifie_le) VALUES (1, 1, 'LAN', '192.0.2.0/24', 1, 1), (2, 1, 'Large', '10.0.0.0/16', 1, 1)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1), (2, 'Relais-02', 2), (3, 'Relais-03', 1)`,
		`INSERT INTO boitiers (id, nom, site_id, revoque_le) VALUES (4, 'Relais-04', 1, 5)`,
		`UPDATE boitiers SET mode = 'lite' WHERE id = 3`,
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (51, 'Tools', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (51, 'outils.lancer', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, tous_sites, mdp_hash, cree_le) VALUES (4, 'ines@exemple.test', 'Ines', 'technicien', 51, 0, 'x', 1)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (4, 1)`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES ('` + store.HashJeton("session-ines") + `', 4, 1, 9999999999, 'ok', 'totp')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connectes = map[int64]bool{1: true, 2: true, 3: true}
	fa.SetLite(3, agentproto.CapShell, agentproto.CapToolPing)
	return d, send
}

func readSchedule(t *testing.T, d *app.Deps, id int64) (string, int64) {
	t.Helper()
	var h string
	var b int64
	if err := d.DB.QueryRow(`SELECT survey_time, IFNULL(survey_box_id, 0) FROM site_reseaux WHERE id = ?`, id).Scan(&h, &b); err != nil {
		t.Fatal(err)
	}
	return h, b
}

// TestSurveyScheduleForm: the right to run the tools sets the nightly
// survey, with a box of the site that can scan; refused inputs write
// nothing; "never" clears it.
func TestSurveyScheduleForm(t *testing.T) {
	d, send := scheduleBench(t)
	const path = "/sites/1/networks/1/survey/schedule"
	if w := send("POST", path, url.Values{"schedule": {"nightly"}, "time": {"03:30"}, "box": {"1"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("without the tools right: %d", w.Code)
	}
	if w := send("POST", "/sites/2/networks/1/survey/schedule", url.Values{"schedule": {"nightly"}, "time": {"03:30"}, "box": {"1"}}, "ines"); w.Code != http.StatusNotFound {
		t.Errorf("invisible site: %d", w.Code)
	}
	for name, f := range map[string]url.Values{
		"time":           {"schedule": {"nightly"}, "time": {"25:00"}, "box": {"1"}},
		"empty time":     {"schedule": {"nightly"}, "time": {""}, "box": {"1"}},
		"other site":     {"schedule": {"nightly"}, "time": {"03:30"}, "box": {"2"}},
		"lite, no scan":  {"schedule": {"nightly"}, "time": {"03:30"}, "box": {"3"}},
		"revoked":        {"schedule": {"nightly"}, "time": {"03:30"}, "box": {"4"}},
		"unknown choice": {"schedule": {"hourly"}, "time": {"03:30"}, "box": {"1"}},
	} {
		if w := send("POST", path, f, "ines"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `class="badge ko"`) || !strings.Contains(w.Body.String(), `id="survey-schedule" data-fenetre open`) {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := send("POST", "/sites/1/networks/2/survey/schedule", url.Values{"schedule": {"nightly"}, "time": {"03:30"}, "box": {"1"}}, "ines"); w.Code != http.StatusBadRequest {
		t.Errorf("network larger than a /22: %d", w.Code)
	}
	if h, b := readSchedule(t, d, 1); h != "" || b != 0 {
		t.Fatalf("written after refusals: %q %d", h, b)
	}
	// Ines may run the tools without documenting: she sets the schedule.
	if w := send("POST", path, url.Values{"schedule": {"nightly"}, "time": {"03:30"}, "box": {"1"}}, "ines"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/networks/1" {
		t.Fatalf("schedule: %d %s", w.Code, w.Body)
	}
	if h, b := readSchedule(t, d, 1); h != "03:30" || b != 1 {
		t.Fatalf("schedule = %q %d", h, b)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_network_survey_scheduled' AND acteur_id = 4 AND detail = 'LAN · Clinique Nord · 03:30 · Relais-01'`); n != 1 {
		t.Error("journal of the schedule")
	}
	// Editing the network keeps its schedule.
	if w := send("POST", "/sites/1/networks/1", url.Values{"nom": {"LAN"}, "sous_reseau": {"192.0.2.0/24"}, "note": {"x"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if h, b := readSchedule(t, d, 1); h != "03:30" || b != 1 {
		t.Fatalf("schedule after an edit = %q %d", h, b)
	}
	// The page: the schedule shown to all, the window to the tools right,
	// offering the boxes that can scan.
	body := send("GET", "/sites/1/networks/1", nil, "ines").Body.String()
	for _, m := range []string{`id="survey-schedule"`, `action="/sites/1/networks/1/survey/schedule"`, `<option value="1" selected>Relais-01</option>`, `value="03:30"`, "03:30 · Relais-01"} {
		if !strings.Contains(body, m) {
			t.Errorf("page without %q", m)
		}
	}
	for _, m := range []string{`<option value="2"`, `<option value="3"`, `<option value="4"`} {
		if strings.Contains(body, m) {
			t.Errorf("page offers %s", m)
		}
	}
	body = send("GET", "/sites/1/networks/1", nil, "zoe").Body.String()
	if strings.Contains(body, `id="survey-schedule"`) || !strings.Contains(body, "03:30 · Relais-01") {
		t.Error("read-only page")
	}
	// A lite box announcing the scan is offered.
	d.Agents.(*apptest.FauxAgents).SetLite(3, agentproto.CapShell, agentproto.CapToolScan)
	if body := send("GET", "/sites/1/networks/1", nil, "ines").Body.String(); !strings.Contains(body, `<option value="3">Relais-03</option>`) {
		t.Error("lite box with the scan not offered")
	}
	// Without a script, the window opens on its own page.
	if body := send("GET", path, nil, "ines").Body.String(); !strings.Contains(body, `id="survey-schedule" data-fenetre open`) {
		t.Error("window page")
	}
	if w := send("POST", path, url.Values{"schedule": {"never"}}, "ines"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if h, b := readSchedule(t, d, 1); h != "" || b != 0 {
		t.Fatalf("never = %q %d", h, b)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_network_survey_unscheduled' AND detail = 'LAN · Clinique Nord'`); n != 1 {
		t.Error("journal of the removal")
	}
}

// TestSurveyMenuOffersBoxesThatCanScan: the manual survey menu leaves out
// a lite box that does not announce the scan.
func TestSurveyMenuOffersBoxesThatCanScan(t *testing.T) {
	_, send := scheduleBench(t)
	body := send("GET", "/sites/1/networks/1", nil, "marc").Body.String()
	if !strings.Contains(body, `action="/devices/1/tools/scan"`) || strings.Contains(body, `action="/devices/3/tools/scan"`) {
		t.Error("manual survey menu")
	}
}

// dbAgents is a gateway that, like the real one, reads the database to
// tell whether an offline box is lite.
type dbAgents struct {
	*apptest.FauxAgents
	d *app.Deps
}

func (a dbAgents) Lite(id int64) bool {
	var mode string
	err := a.d.DB.QueryRow(`SELECT mode FROM boitiers WHERE id = ?`, id).Scan(&mode)
	return err == nil && mode == agentproto.ModeLite
}

// TestNetworkPageWithOfflineBox: the gateway queries the database for an
// offline box, and the store has a single connection; the network page
// must not ask it while still reading the boxes, or the whole hub blocks.
func TestNetworkPageWithOfflineBox(t *testing.T) {
	d, send := scheduleBench(t)
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connectes = map[int64]bool{}
	d.Agents = dbAgents{fa, d}
	done := make(chan int, 1)
	go func() { done <- send("GET", "/sites/1/networks/1", nil, "marc").Code }()
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Errorf("network page: %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("network page blocked on the database")
	}
}
