package boitiers

import (
	"strings"
	"testing"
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
