package reglages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// TestReglagesRedirigent: /settings keeps its POST, the GET page moves.
func TestReglagesRedirigent(t *testing.T) {
	_, mux := hub(t)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.ConnecterComme(httptest.NewRequest("GET", "/settings", nil), admin))
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings/devices" {
		t.Fatalf("GET /settings : %d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestReglagesAdminSeul: the settings' Boîtiers page is for the admin.
func TestReglagesAdminSeul(t *testing.T) {
	_, mux := hub(t)
	if w := lirePage(mux, tech); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
	if w := lirePage(mux, admin); w.Code != http.StatusOK {
		t.Errorf("admin : %d", w.Code)
	}
}

// TestReglagesBoitiersUneCarteWifi: a single management Wi‑Fi card, with
// its switch, its application and its two actions; then the Accès et
// système card; the settings' sub-navigation.
func TestReglagesBoitiersUneCarteWifi(t *testing.T) {
	d, mux := hub(t)
	ajouterBoitier(t, d, "Relais-01", nil, 1)
	corps := lirePage(mux, admin).Body.String()
	if n := strings.Count(corps, "<h2>Wi‑Fi de gestion"); n != 1 {
		t.Errorf("%d cartes Wi‑Fi", n)
	}
	for _, m := range []string{
		`<h1>Réglages</h1>`, `<nav class="sub"`, `class="on" href="/settings/devices"`,
		`action="/settings/wifi/management" data-elevation`, `role="switch" aria-checked="true"`,
		`name="wifi_nom"`, `name="wifi_mdp"`, `name="carte" value="wifi"`, "Enregistrer et pousser",
		`form="f-wifi-rotation"`, `id="f-wifi-rotation" method="post" action="/settings/wifi/rotate" data-elevation`,
		"Changer le mot de passe partout", "1 sur 1 boîtier<",
		"<h2>Accès et système", `name="carte" value="systeme"`, `name="ssh_mdp"`, `name="web_reseau_client"`, `name="fuseau"`,
		`<span class="grp">Secours</span>`, `name="ntp"`, `name="dns_secours"`, `class="savebar formbar"`,
	} {
		if !strings.Contains(corps, m) {
			t.Errorf("page sans %q", m)
		}
	}
	// The update policy is not here: it is in the Agent card.
	if strings.Contains(corps, `name="maj_agent"`) {
		t.Error("politique de mise à jour dans la carte Accès et système")
	}
}

// TestEnregistrerUneCarte: each card only writes its fields; the other
// settings keep their value.
func TestEnregistrerUneCarte(t *testing.T) {
	d, mux := hub(t)
	f := formulaire()
	f.Set("ssh_mdp", "1")
	f.Set("maj_agent", "manuel")
	poster(mux, "/settings", f, admin)
	if w := poster(mux, "/settings", url.Values{"carte": {"wifi"}, "wifi_nom": {"Gestion-2"}, "wifi_mdp": {""}}, admin); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/devices" {
		t.Fatalf("carte wifi : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	r := courants(t, d)
	if r.WifiNom != "Gestion-2" || !r.SSHMotDePasse || r.MajAgent != "manuel" {
		t.Fatalf("après la carte Wi‑Fi : %+v", r)
	}
	if w := poster(mux, "/settings", url.Values{"carte": {"systeme"}, "web_reseau_client": {"tous"}, "fuseau": {"UTC"}, "ntp": {"192.0.2.1"}, "dns_secours": {""}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("carte système : %d\n%s", w.Code, w.Body)
	}
	r = courants(t, d)
	if r.WifiNom != "Gestion-2" || r.SSHMotDePasse || r.WebReseauClient != "tous" || r.Fuseau != "UTC" || r.MajAgent != "manuel" {
		t.Fatalf("après la carte système : %+v", r)
	}
	if w := poster(mux, "/settings", url.Values{"carte": {"agent"}, "maj_agent": {"auto"}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("carte agent : %d\n%s", w.Code, w.Body)
	}
	if r = courants(t, d); r.MajAgent != "auto" || r.Fuseau != "UTC" || r.WifiNom != "Gestion-2" {
		t.Fatalf("après la carte agent : %+v", r)
	}
	// Input error: 400, the page redisplays the entered value.
	w := poster(mux, "/settings", url.Values{"carte": {"systeme"}, "web_reseau_client": {"tous"}, "fuseau": {"UTC"}, "ntp": {"-x-"}, "dns_secours": {""}}, admin)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `value="-x-"`) || !strings.Contains(w.Body.String(), `class="badge ko"`) {
		t.Fatalf("saisie invalide : %d", w.Code)
	}
	if courants(t, d).NTP != "192.0.2.1" {
		t.Error("NTP invalide enregistré")
	}
}

// TestAffichageAuFuseauDuHub: the interface displays the times in the
// configured time zone, the one that dates the configuration files, from
// startup and after a change.
func TestAffichageAuFuseauDuHub(t *testing.T) {
	d, mux := hub(t)
	if loc := ui.FuseauAffiche(); loc.String() != "Europe/Paris" {
		t.Fatalf("au démarrage : %s", loc)
	}
	if w := poster(mux, "/settings", url.Values{"carte": {"systeme"}, "web_reseau_client": {"tous"}, "fuseau": {"America/Chicago"}, "ntp": {"192.0.2.1"}, "dns_secours": {""}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("carte système : %d\n%s", w.Code, w.Body)
	}
	if loc := ui.FuseauAffiche(); loc.String() != "America/Chicago" || Fuseau(context.Background(), d).String() != "America/Chicago" {
		t.Fatalf("après le changement : %s", loc)
	}
}

// TestSingleTimeZone: the page offers one time zone, the "Access and
// system" card's; the hub's own setting and its route are gone.
func TestSingleTimeZone(t *testing.T) {
	d, mux := hub(t)
	corps := lirePage(mux, admin).Body.String()
	if n := strings.Count(corps, `id="f-fuseau`); n != 1 || !strings.Contains(corps, `<select class="sel" id="f-fuseau" name="fuseau">`) || strings.Contains(corps, "fuseau_hub") {
		t.Errorf("%d menu(s) de fuseau :\n%s", n, corps)
	}
	if w := poster(mux, "/settings/hub/timezone", url.Values{"fuseau_hub": {"America/Chicago"}}, admin); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("ancienne route : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle = 'fuseau_hub'`).Scan(&n)
	if n != 0 {
		t.Error("fuseau_hub écrit")
	}
}
