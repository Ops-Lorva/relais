package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/droits"
)

// TestTabsByRight runs a real hub and agent. A technician whose group
// loses ONE right: the tab or entry disappears from the device page and
// from the list panel, and every matching route (GET, POST, WebSocket)
// refuses.
func TestTabsByRight(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	marc := creerTechnicien(t, h, admin, "Marc", site)
	a := appairerBoitier(t, h, admin, "Relais-QA", site)
	id := a.Rep.BoitierID
	box := fmt.Sprintf("/devices/%d", id)
	var marcID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE email = 'marc@exemple.test'`).Scan(&marcID); err != nil {
		t.Fatal(err)
	}
	groupe := 100
	// setDroits puts marc in a new group holding the Technician rights
	// minus retirer.
	setDroits := func(retirer ...string) {
		t.Helper()
		groupe++
		if _, err := h.D.DB.Exec(`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (?, ?, 0)`, groupe, fmt.Sprint("qa", groupe)); err != nil {
			t.Fatal(err)
		}
	haut:
		for c := range droits.Technicien() {
			for _, r := range retirer {
				if c == r {
					continue haut
				}
			}
			if _, err := h.D.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (?, ?, 0)`, groupe, c); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.D.DB.Exec(`UPDATE utilisateurs SET groupe_droits_id = ? WHERE id = ?`, groupe, marcID); err != nil {
			t.Fatal(err)
		}
	}
	liens := map[string]string{ // tab -> link in the device page
		"terminal": box + "/terminal\"", "web": box + "/web\"", "scripts": box + "/scripts\"",
		"tools": box + "/tools\"", "network": box + "/network\"", "history": box + "/history\"",
		"prepare": "/operations/new?device=",
	}
	panneau := func(n *navigateur) string { return n.get(fmt.Sprintf("/devices?sel=%d", id)).Corps }

	// Full accounts: every tab.
	setDroits()
	for nom, n := range map[string]*navigateur{"Technician": marc, "Administrator": admin} {
		corps := exiger(t, "fiche "+nom, n.get(box), http.StatusOK).Corps
		for onglet, lien := range liens {
			if !strings.Contains(corps, lien) {
				t.Errorf("%s : onglet %s absent de la fiche", nom, onglet)
			}
		}
		p := panneau(n)
		for _, l := range []string{box + "/terminal?c=shell", box + "/tools", box + "/scripts"} {
			if !strings.Contains(p, l) {
				t.Errorf("%s : %s absent du panneau", nom, l)
			}
		}
	}

	elev := marc.elever()
	post := func(chemin string, f url.Values) int {
		if f == nil {
			f = url.Values{}
		}
		f.Set("elevation", elev)
		return marc.post(chemin, f).Code
	}
	wsCode := func(chemin string) int {
		ctx, annuler := context.WithTimeout(context.Background(), 10*time.Second)
		defer annuler()
		ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(marc.base, "http")+chemin,
			&websocket.DialOptions{HTTPClient: marc.client, Subprotocols: []string{"relais", "relais.elevation." + elev}})
		if err == nil {
			ws.CloseNow()
			return 101
		}
		if res != nil {
			return res.StatusCode
		}
		return -1
	}
	type cas struct {
		retirer []string
		cache   []string // tabs/entries missing from the device page
		panneau []string // links missing from the panel
		gets    []string
		posts   []string
		ws      []string
	}
	cas403 := map[string]cas{
		"scripts.lancer": {retirer: []string{droits.ScriptsLancer}, cache: []string{"scripts", "prepare"},
			panneau: []string{box + "/scripts"},
			gets:    []string{box + "/scripts", box + "/scripts/x", "/operations/new?device=" + fmt.Sprint(id)},
			posts:   []string{box + "/scripts/x", box + "/scripts/x/reread", box + "/terminal/x", "/operations"}},
		"reseau.profil": {retirer: []string{droits.ReseauProfil}, cache: []string{"network"},
			gets:  []string{box + "/network", box + "/network/profiles/new", box + "/network/profiles/1"},
			posts: []string{box + "/profiles", box + "/profiles/1/retire", box + "/profiles/activate", box + "/profiles/planned"}},
		"outils.lancer": {retirer: []string{droits.OutilsLancer}, cache: []string{"tools"}, panneau: []string{box + "/tools"},
			gets:  []string{box + "/tools", box + "/tools/runs/1", box + "/tools/runs/1/events", box + "/tools/runs/1/capture"},
			posts: []string{box + "/tools/ping", box + "/tools/runs/1/stop", box + "/tools/runs/1/capture"}},
		"web.ouvrir": {retirer: []string{droits.WebOuvrir}, cache: []string{"web"},
			gets:  []string{box + "/web"},
			posts: []string{box + "/web/fill"},
			ws:    []string{fmt.Sprintf("/ws/web?device=%d&url=10.0.0.1", id), fmt.Sprintf("/ws/web/nav?device=%d&screen=abcdefgh", id)}},
		"console+ssh": {retirer: []string{droits.ConsoleOuvrir, droits.SSHDeclare}, cache: []string{"terminal"},
			panneau: []string{box + "/terminal?c=shell"},
			gets:    []string{box + "/terminal", box + "/terminal?c=shell", box + "/terminal?c=console1"},
			posts:   []string{box + "/connections/ssh", box + "/connections/telnet"},
			ws:      []string{fmt.Sprintf("/ws/terminal?device=%d&port=console1&cols=80&rows=24", id), fmt.Sprintf("/ws/terminal?device=%d&type=ssh&address=10.0.0.1&cols=80&rows=24", id)}},
	}
	for nom, c := range cas403 {
		setDroits(c.retirer...)
		corps := exiger(t, "fiche sans "+nom, marc.get(box), http.StatusOK).Corps
		for _, o := range c.cache {
			if strings.Contains(corps, liens[o]) {
				t.Errorf("sans %s : %s affiché dans la fiche", nom, o)
			}
		}
		if len(c.panneau) > 0 {
			p := panneau(marc)
			for _, l := range c.panneau {
				if strings.Contains(p, l) {
					t.Errorf("sans %s : %s affiché dans le panneau", nom, l)
				}
			}
		}
		for _, g := range c.gets {
			if code := marc.get(g).Code; code != http.StatusForbidden {
				t.Errorf("sans %s : GET %s = %d", nom, g, code)
			}
		}
		for _, p := range c.posts {
			if code := post(p, url.Values{"adresse": {"10.0.0.1"}, "device": {fmt.Sprint(id)}, "script": {"1"}}); code != http.StatusForbidden {
				t.Errorf("sans %s : POST %s = %d", nom, p, code)
			}
		}
		for _, w := range c.ws {
			if code := wsCode(w); code != http.StatusForbidden && code != http.StatusNotFound {
				t.Errorf("sans %s : WS %s = %d", nom, w, code)
			} else {
				t.Logf("sans %s : WS %s = %d", nom, w, code)
			}
		}
	}
	// With console.ouvrir alone: the Terminal tab stays, SSH does not.
	setDroits(droits.SSHDeclare)
	if !strings.Contains(marc.get(box).Corps, liens["terminal"]) {
		t.Error("console.ouvrir seul : Terminal absent")
	}
	setDroits(droits.ConsoleOuvrir)
	corps := marc.get(box + "/terminal").Corps
	if !strings.Contains(corps, liens["terminal"]) {
		t.Error("ssh.declare seul : Terminal absent")
	}
	// Left over: without console.ouvrir, the console and the shell are offered, then refused.
	for _, l := range []string{"?c=shell", "?c=console1"} {
		if strings.Contains(corps, box+"/terminal"+l) {
			t.Logf("CONSTAT ssh.declare seul : le Terminal propose %s, le flux est ensuite refusé (WS %d)", l, wsCode(fmt.Sprintf("/ws/terminal?device=%d&port=console1&cols=80&rows=24", id)))
		}
	}
}

// TestDeclareSSHTelnet declares SSH and telnet end to end through the
// hub: any address the box can reach (public IPv4, IPv6) is accepted,
// and whatever designates the box or a translation to it is refused.
func TestDeclareSSHTelnet(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Lea", site)
	a := appairerBoitier(t, h, admin, "Relais-QA", site)
	id := a.Rep.BoitierID
	elev := lea.elever()
	for _, kind := range []string{"ssh", "telnet"} {
		for _, ok := range []string{"8.8.8.8", "198.51.100.10", "192.168.1.5", "2606:4700::1111", "fd00::10", "100.64.0.9"} {
			r := lea.post(fmt.Sprintf("/devices/%d/connections/%s", id, kind), url.Values{"adresse": {ok}, "elevation": {elev}})
			if r.Code != http.StatusSeeOther {
				t.Errorf("%s %s : %d, attendu 303", kind, ok, r.Code)
			}
		}
		for _, ko := range []string{"127.0.0.1", "127.1", "::1", "0.0.0.0", "::", "169.254.169.254", "fe80::1", "fe80::1%eth0", "224.0.0.1", "ff02::1",
			"255.255.255.255", "::127.0.0.1", "::ffff:8.8.8.8", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::1", "2002:a9fe:a9fe::1",
			"localhost", "example.com", "8.8.8.8/32", "user@8.8.8.8", ""} {
			r := lea.post(fmt.Sprintf("/devices/%d/connections/%s", id, kind), url.Values{"adresse": {ko}, "elevation": {elev}})
			if r.Code == http.StatusSeeOther {
				t.Errorf("%s %q : déclarée", kind, ko)
			}
		}
	}
}
