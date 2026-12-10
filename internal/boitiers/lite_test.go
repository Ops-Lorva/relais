package boitiers

import (
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

func TestFleetLiteBadgeAndPanel(t *testing.T) {
	d, mux := parc(t)
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite', version_agent = '1.4.0' WHERE id = 3`)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '1.4.0' WHERE id = 2`)
	enLigne(d, 3)
	html := faire(t, mux, admin, "GET", "/devices?sel=3", nil).Body.String()
	if !strings.Contains(html, `<a class="rl" href="/devices/3">Relais-03</a> <span class="badge">lite</span>`) {
		t.Error("fleet: no lite badge on the lite box")
	}
	if strings.Contains(html, `<a class="rl" href="/devices/2">Relais-02</a> <span class="badge">lite</span>`) {
		t.Error("fleet: lite badge on a full box")
	}
	panneau := html[strings.Index(html, `<aside class="drawer open"`):]
	if strings.Contains(panneau, `href="/devices/3/scripts"`) {
		t.Error("panel: Scripts offered for a lite box")
	}
	for _, m := range []string{`href="/devices/3/terminal?c=shell"`, `href="/devices/3/tools"`, `href="/devices/3/history"`} {
		if !strings.Contains(panneau, m) {
			t.Errorf("panel without %q", m)
		}
	}
}

func TestSheetLiteTabs(t *testing.T) {
	d, mux := parc(t)
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 4`)
	enLigne(d, 4)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	onglets := html[strings.Index(html, `<nav class="tabs"`):]
	onglets = onglets[:strings.Index(onglets, "</nav>")]
	for _, absent := range []string{`/devices/4/web`, `/devices/4/scripts`, `/devices/4/network`} {
		if strings.Contains(onglets, absent) {
			t.Errorf("lite sheet tab %q", absent)
		}
	}
	if !strings.Contains(html, `<span class="badge">lite</span>`) {
		t.Error("lite sheet without its badge")
	}
}

// TestSheetLiteOverview: neither the "ready to go" card (tunnel, profiles,
// settings) nor the management Wi-Fi on a lite box.
func TestSheetLiteOverview(t *testing.T) {
	d, mux := parc(t)
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 4`)
	html := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	for _, absent := range []string{`action="/devices/4/wifi"`, `name="wifi_gestion"`, `/operations/new?device=4`, "Prêt à partir"} {
		if strings.Contains(html, absent) {
			t.Errorf("lite overview with %q", absent)
		}
	}
	full := faire(t, mux, admin, "GET", "/devices/2", nil).Body.String()
	if !strings.Contains(full, `action="/devices/2/wifi"`) {
		t.Error("full box overview without its Wi-Fi")
	}
}

func TestPairingCodeLiteMode(t *testing.T) {
	d, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	for _, m := range []string{`<select class="sel" name="mode">`, `<option value="" selected>Boîtier</option>`, `<option value="lite">Agent lite</option>`} {
		if !strings.Contains(html, m) {
			t.Errorf("add form without %q", m)
		}
	}
	if w := faire(t, mux, lea, "POST", "/devices/new", url.Values{"nom": {"Unifi-01"}, "mode": {"lite"}}); w.Code != 403 {
		t.Errorf("technician POST: code %d", w.Code)
	}

	r := httptest.NewRequest("POST", "/devices/new", strings.NewReader(url.Values{"nom": {"Unifi-01"}, "site_id": {"1"}, "mode": {"lite"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "hub.exemple.fr"
	d.Cfg.URLPublique = "https://relais.example.com"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), "fr"))
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	html = w.Body.String()
	m := regexp.MustCompile(`class="code">([^<]+)<`).FindStringSubmatch(html)
	if m == nil {
		t.Fatal("no code on the page")
	}
	if !strings.Contains(html, "sudo RELAIS_PAIRING_CODE="+m[1]+" sh install-lite.sh --hub https://relais.example.com") {
		t.Errorf("lite pairing command missing:\n%s", html)
	}
	if strings.Contains(html, "relais-agent appairer") {
		t.Error("full pairing command shown for a lite code")
	}
	var mode string
	d.DB.QueryRow(`SELECT mode FROM codes_appairage WHERE code_hash = ?`, store.HashJeton(agentproto.NormaliserCode(m[1]))).Scan(&mode)
	if mode != agentproto.ModeLite {
		t.Fatalf("codes_appairage.mode = %q", mode)
	}
	html = faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	if !strings.Contains(html, `Unifi-01 <span class="badge">lite</span>`) {
		t.Error("issued codes: no lite badge")
	}

	// A box code stays the default; an unknown mode is refused.
	faire(t, mux, admin, "POST", "/devices/new", url.Values{"nom": {"Relais-09"}})
	d.DB.QueryRow(`SELECT mode FROM codes_appairage WHERE nom = 'Relais-09'`).Scan(&mode)
	if mode != "" {
		t.Fatalf("box code mode = %q", mode)
	}
	faire(t, mux, admin, "POST", "/devices/new", url.Values{"nom": {"Relais-10"}, "mode": {"turbo"}})
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM codes_appairage WHERE nom = 'Relais-10'`).Scan(&n)
	if n != 0 {
		t.Fatal("code created with an unknown mode")
	}
}
