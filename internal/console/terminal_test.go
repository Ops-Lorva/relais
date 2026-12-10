package console

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/executions"
)

// page returns the code and body of GET url for lea, in French.
func (b *banc) page(t *testing.T, url string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, apptest.EnLangue(httptest.NewRequest("GET", url, nil), "fr"))
	return w.Code, w.Body.String()
}

// connexionsDeTest: console1 plugged in without an answer, console2 that
// answers (named sw-acces-01 by the prompt), a declared SSH address.
func connexionsDeTest(t *testing.T, b *banc) {
	t.Helper()
	for _, q := range []string{
		`UPDATE ports_console SET adaptateur = 1, repond = 0 WHERE boitier_id = 1 AND port_id = 'console1'`,
		`INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond, nom_lu) VALUES (1, 'console2', 'Console 2', 1, 1, 'sw-acces-01')`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'ssh', '192.0.2.10', 22, 0)`,
		`UPDATE boitiers SET version_agent = '0.7.0' WHERE id = 1`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTerminalConnexionParDefaut: without c, the first console that
// answers is opened; the selector shows consoles, SSH address and shell.
func TestTerminalConnexionParDefaut(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	code, corps := b.page(t, "/devices/1/terminal")
	if code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	for _, m := range []string{`data-terminal`, `data-port="console2"`, `data-boitier="1"`,
		`href="/devices/1/terminal?c=console1"`, `href="/devices/1/terminal?c=console2" aria-pressed="true"`,
		`href="/devices/1/terminal?c=ssh%3A192.0.2.10"`, `href="/devices/1/terminal?c=shell"`,
		"sw-acces-01", "Shell du boîtier", `class="tabs"`, `aria-current="page">Terminal`,
		`data-action="main"`, `data-action="rendre"`, `data-action="break"`, "/static/js/terminal.js"} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
}

// TestTerminalCInconnuIgnore: an unknown, removed or undeclared
// connection leads to the default connection.
func TestTerminalCInconnuIgnore(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	for _, c := range []string{"console9", "ssh:203.0.113.9", "telnet:192.0.2.10", "console", "", "shell2"} {
		code, corps := b.page(t, "/devices/1/terminal?c="+url.QueryEscape(c))
		if code != http.StatusOK || !strings.Contains(corps, `data-port="console2"`) {
			t.Errorf("c=%q : %d", c, code)
		}
	}
	// A chosen console is opened, even silent.
	if _, corps := b.page(t, "/devices/1/terminal?c=console1"); !strings.Contains(corps, `data-port="console1"`) || !strings.Contains(corps, "pas de réponse") {
		t.Error("console1 non ouverte")
	}
}

// TestTerminalCInjection: a hostile value of c or side never comes out,
// neither raw nor escaped.
func TestTerminalCInjection(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	for _, charge := range []string{`"><img src=x onerror=alert(1)>`, `'><svg onload=alert(1)>`, `javascript:alert(1)`} {
		for _, p := range []string{"c", "side", "s"} {
			code, corps := b.page(t, "/devices/1/terminal?"+p+"="+url.QueryEscape(charge))
			if code != http.StatusOK {
				t.Fatalf("%s : %d", p, code)
			}
			for _, x := range []string{"onerror", "onload", "javascript:", "&lt;img", "&lt;svg"} {
				if strings.Contains(corps, x) {
					t.Errorf("%s=%q : %q ressort", p, charge, x)
				}
			}
		}
	}
}

// TestShellExigeElevation: the shell opens in the Terminal tab; the
// stream stays under elevation (TestShellElevation) and the page opens
// nothing.
func TestShellExigeElevation(t *testing.T) {
	b := nouveauBanc(t)
	code, corps := b.page(t, "/devices/1/terminal?c=shell")
	if code != http.StatusOK || !strings.Contains(corps, `data-type="shell"`) || strings.Contains(corps, `data-port=`) {
		t.Fatalf("%d", code)
	}
	if !strings.Contains(corps, `href="/devices/1/terminal?c=shell" aria-pressed="true"`) {
		t.Error("segment shell non choisi")
	}
	if b.ouvert != 0 {
		t.Fatal("flux ouvert par la page")
	}
	w := httptest.NewRecorder()
	b.hubSession(lea, b.session(lea.ID, "totp")).ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&type=shell", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("flux sans élévation : %d", w.Code)
	}
}

// TestShellRedirige: the old shell page leads to the Terminal tab.
func TestShellRedirige(t *testing.T) {
	b := nouveauBanc(t)
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/shell", nil))
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/devices/1/terminal?c=shell" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestSSHAgentAncienBadge: an SSH address stays in the selector; with a
// 0.6.1 agent, the terminal gives way to the "à mettre à jour" badge.
func TestSSHAgentAncienBadge(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.1' WHERE id = 1`)
	code, corps := b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10")
	if code != http.StatusOK || strings.Contains(corps, "data-terminal") {
		t.Fatalf("%d", code)
	}
	if !strings.Contains(corps, `href="/devices/1/terminal?c=ssh%3A192.0.2.10" aria-pressed="true"`) || !strings.Contains(corps, "Agent à mettre à jour") {
		t.Error("badge ou segment absent")
	}
	// Agent 0.7.0: the SSH terminal, without an update badge.
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.7.0' WHERE id = 1`)
	if _, corps := b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10"); !strings.Contains(corps, `data-ssh="192.0.2.10"`) || strings.Contains(corps, "Agent à mettre à jour") {
		t.Error("terminal SSH avec un agent 0.7.0")
	}
}

// TestTerminalEtats: offline, without an adapter, invisible box.
func TestTerminalEtats(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	b.d.DB.Exec(`UPDATE ports_console SET adaptateur = 0 WHERE port_id = 'console1'`)
	if _, corps := b.page(t, "/devices/1/terminal?c=console1"); strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Pas d&#39;adaptateur sur la console 1") {
		t.Error("sans adaptateur")
	}
	b.d.Agents.(*apptest.FauxAgents).Deconnecter(1)
	if _, corps := b.page(t, "/devices/1/terminal"); strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Hors ligne") {
		t.Error("hors ligne")
	}
	for _, u := range []string{"/devices/99/terminal", "/devices/x/terminal"} {
		if code, _ := b.page(t, u); code != http.StatusNotFound {
			t.Errorf("%s : %d", u, code)
		}
	}
}

// TestTerminalActionsDeMaintenance: with the executions mounted, the tab
// carries the action bar of the chosen connection and the panel requested
// by side; without them, no bar.
func TestTerminalActionsDeMaintenance(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	if _, corps := b.page(t, "/devices/1/terminal?c=console2"); strings.Contains(corps, "actbar") {
		t.Fatal("barre sans exécutions")
	}
	b.mux = http.NewServeMux()
	Register(b.mux, b.d)
	executions.Register(b.mux, b.d)
	_, corps := b.page(t, "/devices/1/terminal?c=console2")
	for _, m := range []string{`class="actbar"`, `href="/devices/1/terminal?c=console2&amp;side=run"`, "Lancer un script", "Sauvegarder la configuration", `data-port="console2"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	_, corps = b.page(t, "/devices/1/terminal?c=console2&side=run")
	for _, m := range []string{`termwrap has-side`, `class="side"`, `name="q"`, `data-port="console2"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("panneau : manque %q", m)
		}
	}
	// Shell: Lancer un script and Outils, neither backup nor IOS.
	_, corps = b.page(t, "/devices/1/terminal?c=shell")
	if !strings.Contains(corps, `href="/devices/1/tools"`) || strings.Contains(corps, "Sauvegarder la configuration") {
		t.Error("barre du shell")
	}
}

// TestTerminalBoutonsDansLEtatAttendu: the bar arrives in the state the
// connection will give, without waiting for terminal.js: alone on the
// console, control is ours (Rendre, Break, "Vous avez la main"); someone
// else in the room, Prendre la main; the shell, Rendre; an SSH address,
// nothing before "Se connecter".
func TestTerminalBoutonsDansLEtatAttendu(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	b.mux = http.NewServeMux()
	monter(b.mux, b.d, b.salles)
	visibles := func(corps string) (main, rendre, brk bool, etat string) {
		t.Helper()
		for _, a := range []struct {
			nom string
			v   *bool
		}{{"main", &main}, {"rendre", &rendre}, {"break", &brk}} {
			i := strings.Index(corps, `data-action="`+a.nom+`"`)
			if i < 0 {
				continue
			}
			fin := strings.Index(corps[i:], ">")
			*a.v = !strings.Contains(corps[i:i+fin], "hidden")
		}
		if i := strings.Index(corps, "<span data-etat>"); i >= 0 {
			etat = corps[i+len("<span data-etat>") : i+strings.Index(corps[i:], "</span>")]
		}
		return
	}
	_, corps := b.page(t, "/devices/1/terminal?c=console2")
	if m, r, k, e := visibles(corps); m || !r || !k || e != "Vous avez la main" {
		t.Errorf("seul : main %v, rendre %v, break %v, état %q", m, r, k, e)
	}
	c, err := b.salles.Rejoindre(Cible{BoitierID: 1, Boitier: "Relais-01", Port: "console2", NomPort: "sw-acces-01"}, marc, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	_, corps = b.page(t, "/devices/1/terminal?c=console2")
	if m, r, k, e := visibles(corps); !m || r || k || e != "" {
		t.Errorf("salle occupée : main %v, rendre %v, break %v, état %q", m, r, k, e)
	}
	c.Quitter()
	// The emptied room closes; wait for it to be removed.
	for i := 0; ; i++ {
		b.salles.mu.Lock()
		_, reste := b.salles.salles[cleSalle{boitier: 1, port: "console2"}]
		b.salles.mu.Unlock()
		if !reste {
			break
		}
		if i == 200 {
			t.Fatal("salle jamais fermée")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Page reloaded: the previous tab, ours, has not yet left the room; it
	// leaves it on departing and control comes back to the new page.
	b.mu.Lock()
	b.flux = nouveauFauxFlux()
	b.mu.Unlock()
	c, err = b.salles.Rejoindre(Cible{BoitierID: 1, Boitier: "Relais-01", Port: "console2", NomPort: "sw-acces-01"}, lea, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	_, corps = b.page(t, "/devices/1/terminal?c=console2")
	if m, r, k, e := visibles(corps); m || !r || !k || e != "Vous avez la main" {
		t.Errorf("page rechargée : main %v, rendre %v, break %v, état %q", m, r, k, e)
	}
	c.Quitter()
	_, corps = b.page(t, "/devices/1/terminal?c=shell")
	if m, r, _, e := visibles(corps); m || !r || e != "" {
		t.Errorf("shell : main %v, rendre %v, état %q", m, r, e)
	}
	_, corps = b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10")
	if m, r, _, _ := visibles(corps); m || r {
		t.Errorf("SSH : main %v, rendre %v", m, r)
	}
}
