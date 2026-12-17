package boitiers

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/outils"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

var (
	admin = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	// Marc: Clinique Nord, and the default site like every technician
	// (sites_visibles).
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1, 9}}
)

// parc prepares: Clinique Nord (1), Cabinet Est (2), Bureau (9, default
// site); Relais-04 on Clinique Nord with two ports (console1 answers, name
// read SW-CLINIQUE; console2 silent), Relais-02 on Cabinet Est without a
// port, Relais-03 at the Bureau.
func parc(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := apptest.Deps(t)
	maintenant := time.Now().Unix()
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 1, 'x', 0),
			(3, 'marc@exemple.fr', 'Marc', 'technicien', 0, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO sites (id, nom, cree_le, par_defaut) VALUES (9, 'Bureau', 0, 1)`,
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel, reseau_json, vu_le, cree_le) VALUES
			(4, 'Relais-04', 1, '10.77.0.14', '{"profil":"Siège","adresses":["192.0.2.3/24","198.51.100.3/24"],"passerelle":"192.0.2.1","voisin":{"nom":"SW-SIEGE-01","port":"Gi1/0/12","protocole":"cdp"}}', ` + strconv.FormatInt(maintenant, 10) + `, 0),
			(2, 'Relais-02', 2, '10.77.0.3', NULL, 0, 0),
			(3, 'Relais-03', 9, '10.77.0.4', NULL, 0, 0)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (4, 1, 100), (2, 2, 100), (3, 9, 100)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond, vitesse, serie) VALUES
			(4, 'console1', 'FTDI', 1, 1, 9600, 'FOC2741X0AB'),
			(4, 'console2', 'Prolific', 1, 0, 9600, '')`,
		`UPDATE ports_console SET nom_lu = 'SW-CLINIQUE', nom_lu_le = 1 WHERE boitier_id = 4 AND port_id = 'console1'`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux
}

func faire(t *testing.T, mux http.Handler, u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	if u != nil {
		r = apptest.ConnecterComme(r, u)
	}
	r = apptest.EnLangue(r, "fr")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func enLigne(d *app.Deps, id int64) { d.Agents.(*apptest.FauxAgents).Connecter(id) }

func TestParcFiltreParSite(t *testing.T) {
	_, mux := parc(t)
	w := faire(t, mux, marcNord, "GET", "/devices", nil)
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	html := w.Body.String()
	for _, m := range []string{"Relais-04", "Relais-03"} {
		if !strings.Contains(html, m) {
			t.Errorf("parc sans %s", m)
		}
	}
	if strings.Contains(html, "Relais-02") {
		t.Error("Relais-02 (autre site) visible")
	}
}

func TestParcColonnes(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 3)
	html := faire(t, mux, admin, "GET", "/devices", nil).Body.String()
	for _, m := range []string{"SW-CLINIQUE", "Console 2", `<span class="mono">192.0.2.3/24</span>`, "Clinique Nord", `href="/devices/new"`,
		`<th class="hide-s">Côté client</th><th class="hide-s">Agent</th>`} {
		if !strings.Contains(html, m) {
			t.Errorf("parc sans %q", m)
		}
	}
	// Online first, then by name.
	i3, i2, i4 := strings.Index(html, "Relais-03"), strings.Index(html, "Relais-02"), strings.Index(html, "Relais-04")
	if !(i3 < i2 && i2 < i4) {
		t.Errorf("ordre : 03=%d 02=%d 04=%d", i3, i2, i4)
	}
	if strings.Contains(faire(t, mux, lea, "GET", "/devices", nil).Body.String(), `href="/devices/new"`) {
		t.Error("technicien : bouton Ajouter visible")
	}
}

// noms returns the boxes listed by the page, in order.
func noms(t *testing.T, mux http.Handler, u *app.Utilisateur, chemin string) []string {
	t.Helper()
	html := faire(t, mux, u, "GET", chemin, nil).Body.String()
	var l []string
	for _, m := range regexp.MustCompile(`<a class="rl" href="/devices/\d+">([^<]+)</a>`).FindAllStringSubmatch(html, -1) {
		l = append(l, m[1])
	}
	return l
}

// TestListeFiltres: chips All, Online, Offline, To update (agent older
// than 0.7.0) with their counts, filter by site (or without a site),
// search on the name, the site, the consoles and the addresses; an unknown
// value is ignored.
func TestListeFiltres(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.1' WHERE id = 4`)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.7.0' WHERE id IN (2, 3)`)
	tous := []string{"Relais-04", "Relais-02", "Relais-03"}
	for chemin, veut := range map[string][]string{
		"/devices":                   tous,
		"/devices?f=on":              {"Relais-04"},
		"/devices?f=off":             {"Relais-02", "Relais-03"},
		"/devices?f=maj":             {"Relais-04"},
		"/devices?site=2":            {"Relais-02"},
		"/devices?site=9":            {"Relais-03"},
		"/devices?f=bureau":          {"Relais-03"},
		"/devices?f=bureau&site=1":   nil,
		"/devices?site=aucun":        tous,
		"/devices?f=off&site=1":      nil,
		"/devices?q=sw-clin":         {"Relais-04"},
		"/devices?q=198.51.100":      {"Relais-04"},
		"/devices?q=CABINET":         {"Relais-02"},
		"/devices?f=zzz&site=abc&q=": tous,
	} {
		if got := noms(t, mux, admin, chemin); strings.Join(got, ",") != strings.Join(veut, ",") {
			t.Errorf("%s : %v, veut %v", chemin, got, veut)
		}
	}
	html := faire(t, mux, admin, "GET", "/devices?site=2&q=x", nil).Body.String()
	for _, m := range []string{
		`<a class="chip" href="/devices?q=x&amp;site=2" aria-pressed="true">Tous <b>3</b></a>`,
		`<a class="chip" href="/devices?f=on&amp;q=x&amp;site=2" aria-pressed="false"><i class="ok"></i>En ligne <b>1</b></a>`,
		`<a class="chip" href="/devices?f=off&amp;q=x&amp;site=2" aria-pressed="false"><i class="off"></i>Hors ligne <b>2</b></a>`,
		`<a class="chip" href="/devices?f=maj&amp;q=x&amp;site=2" aria-pressed="false"><i class="warn"></i>À mettre à jour <b>1</b></a>`,
		`<a class="chip" href="/devices?f=bureau&amp;q=x&amp;site=2" aria-pressed="false">Bureau <b>1</b></a>`,
		`<option value="">Tous les sites</option>`, `<option value="2" selected>Cabinet Est</option>`, `<option value="9">Bureau</option>`,
		`<input name="q" value="x"`, `data-soumettre`,
	} {
		if !strings.Contains(html, m) {
			t.Errorf("filtres sans %q", m)
		}
	}
	if strings.Contains(html, `value="aucun"`) {
		t.Error("filtre « Sans site » encore proposé")
	}
	if html := faire(t, mux, admin, "GET", "/devices?q=%22%3E%3Cimg+src%3Dx%3E", nil).Body.String(); strings.Contains(html, "<img") {
		t.Error("recherche réinjectée sans échappement")
	}
	// Marc sees neither the box nor the site of Cabinet Est.
	if got := noms(t, mux, marcNord, "/devices?site=2"); strings.Join(got, ",") != "Relais-04,Relais-03" {
		t.Errorf("Marc, site 2 : %v", got)
	}
	if html := faire(t, mux, marcNord, "GET", "/devices", nil).Body.String(); strings.Contains(html, "Cabinet Est") {
		t.Error("Marc : site d'un autre dans le filtre")
	}
	// Each row opens its panel; its name leads to the sheet, without JS.
	html = faire(t, mux, admin, "GET", "/devices?f=on", nil).Body.String()
	if !strings.Contains(html, `<tr data-href="/devices?f=on&amp;sel=4" data-sel="4" tabindex="0">`) || !strings.Contains(html, `<a class="rl" href="/devices/4">Relais-04</a>`) {
		t.Errorf("ligne :\n%s", html)
	}
}

// TestPanneauSel: ?sel= opens the box's panel: connections with "Ouvrir",
// Shell, Tools, Scripts, History, network, last activity, link to the
// sheet; the cross keeps the filters.
func TestPanneauSel(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	for _, q := range []string{
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (4, 'ssh', '192.0.2.10', 22, 1)`,
		`INSERT INTO scripts (id, slug, nom) VALUES (1, 'sauvegarder', 'Sauvegarder la configuration')`,
		`INSERT INTO executions (id, boitier_id, script_id, slug, origine, etat, debut, connexion) VALUES ('e1', 4, 1, 'sauvegarder', 'hub', 'ok', 100, 'console:console1')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	html := faire(t, mux, admin, "GET", "/devices?f=on&sel=4", nil).Body.String()
	panneau := html[strings.Index(html, `<aside class="drawer open"`):]
	for _, m := range []string{
		`<span class="tape" id="panneau-titre">Relais-04</span>`, "En ligne · secours HTTPS", "Clinique Nord",
		`<a class="x" href="/devices?f=on" aria-label="Fermer" data-panneau-fermer>×</a>`,
		"SW-CLINIQUE", `<a class="btn sm r pri" href="/devices/4/terminal?c=console1">Ouvrir</a>`,
		"Console 2", `href="/devices/4/terminal?c=console2"`, "192.0.2.10", `href="/devices/4/terminal?c=ssh%3a192.0.2.10"`,
		`href="/devices/4/terminal?c=shell"`, `href="/devices/4/tools"`, `href="/devices/4/scripts"`, `href="/devices/4/history"`,
		"192.0.2.3/24", "192.0.2.1", "Siège", "10.77.0.14",
		"Dernière activité", "Sauvegarder la configuration · SW-CLINIQUE",
		`<a class="btn" href="/devices/4">Ouvrir la fiche</a>`,
	} {
		if !strings.Contains(panneau, m) {
			t.Errorf("panneau sans %q", m)
		}
	}
	if !strings.Contains(html, `<tr class="sel" data-href=`) {
		t.Error("ligne choisie non marquée")
	}
	// Offline: no "Ouvrir".
	d.Agents.(*apptest.FauxAgents).Deconnecter(4)
	html = faire(t, mux, admin, "GET", "/devices?sel=4", nil).Body.String()
	if strings.Contains(html[strings.Index(html, `<aside`):], ">Ouvrir</a>") {
		t.Error("hors ligne : Ouvrir proposé")
	}
}

// TestPanneauAgentAncien: Shell and Tools require a 0.4.0 agent, Scripts
// a 0.5.0 agent; before that, the button gives way to the "to update"
// badge.
func TestPanneauAgentAncien(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	for _, c := range []struct {
		version        string
		shell, scripts bool
	}{{"0.3.1", false, false}, {"0.4.2", true, false}, {"0.6.1", true, true}} {
		d.DB.Exec(`UPDATE boitiers SET version_agent = ? WHERE id = 4`, c.version)
		html := faire(t, mux, admin, "GET", "/devices?sel=4", nil).Body.String()
		panneau := html[strings.Index(html, `<aside class="drawer open"`):]
		for lien, attendu := range map[string]bool{`href="/devices/4/terminal?c=shell"`: c.shell, `href="/devices/4/tools"`: c.shell, `href="/devices/4/scripts"`: c.scripts} {
			if strings.Contains(panneau, lien) != attendu {
				t.Errorf("%s : %s présent = %v", c.version, lien, !attendu)
			}
		}
		if bloque := !c.shell || !c.scripts; strings.Contains(panneau, `class="badge up"`) != bloque {
			t.Errorf("%s : badge", c.version)
		}
	}
}

// TestPanneauSelInconnu: an unknown, unreadable or out-of-rights sel is
// ignored, without revealing anything.
func TestPanneauSelInconnu(t *testing.T) {
	_, mux := parc(t)
	for _, chemin := range []string{"/devices?sel=2", "/devices?sel=99", "/devices?sel=abc", "/devices?sel=%22%3E%3Cimg%3E"} {
		w := faire(t, mux, marcNord, "GET", chemin, nil)
		html := w.Body.String()
		if w.Code != 200 || strings.Contains(html, "drawer open") || strings.Contains(html, "Relais-02") || strings.Contains(html, "<img") {
			t.Errorf("%s : code %d, panneau ou fuite", chemin, w.Code)
		}
	}
}

// TestOngletsRestentDansLaFiche: the sheet's tabs all lead to pages of the
// sheet, no longer to ?tab=; Overview is the active tab.
func TestOngletsRestentDansLaFiche(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	onglets := html[strings.Index(html, `<nav class="tabs"`):]
	onglets = onglets[:strings.Index(onglets, "</nav>")]
	for _, m := range []string{`<a class="on" href="/devices/4" aria-current="page">Aperçu</a>`, `href="/devices/4/terminal">Terminal</a>`,
		`href="/devices/4/web">Web</a>`, `href="/devices/4/scripts">Scripts</a>`, `href="/devices/4/tools">Outils</a>`, `href="/devices/4/network">Réseau</a>`, `href="/devices/4/history">Historique</a>`} {
		if !strings.Contains(onglets, m) {
			t.Errorf("onglets sans %q", m)
		}
	}
	if strings.Count(onglets, "<a") != 7 || strings.Contains(html, "?tab=") || strings.Contains(html, "/devices/4/shell") || strings.Contains(html, "/equipment") {
		t.Errorf("onglets :\n%s", onglets)
	}
}

// TestOngletsSelonDroits: a right opens a tab; without web.ouvrir no
// link leads to the Web tab, without SSH nor the console no link leads to
// the Terminal tab, without scripts.lancer none to the Scripts tab nor to
// preparing an operation, without reseau.profil none to the Network tab,
// anywhere on the sheet.
func TestOngletsSelonDroits(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	sans := *lea
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.WebOuvrir)
	delete(sans.Droits, droits.SSHDeclare)
	delete(sans.Droits, droits.ConsoleOuvrir)
	delete(sans.Droits, droits.ScriptsLancer)
	delete(sans.Droits, droits.ReseauProfil)
	html := faire(t, mux, &sans, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{"/devices/4/web", "/devices/4/terminal", "/devices/4/scripts", "/devices/4/network", "/operations/new?device=4"} {
		if strings.Contains(html, m) {
			t.Errorf("sheet offers %q without the right", m)
		}
	}
	if !strings.Contains(html, `href="/devices/4/history">Historique</a>`) {
		t.Error("other tabs gone")
	}
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{`href="/devices/4/scripts">Scripts</a>`, `href="/devices/4/network">Réseau</a>`, "/operations/new?device=4"} {
		if !strings.Contains(html, m) {
			t.Errorf("sheet without %q for a technician", m)
		}
	}
	// The list and its side panel: no console, shell, tools nor scripts
	// link either without their rights.
	delete(sans.Droits, droits.OutilsLancer)
	html = faire(t, mux, &sans, "GET", "/devices?sel=4", nil).Body.String()
	for _, m := range []string{"/devices/4/terminal", "/devices/4/tools", "/terminal?c=", "/devices/4/scripts"} {
		if strings.Contains(html, m) {
			t.Errorf("panel offers %q without the right", m)
		}
	}
	html = faire(t, mux, lea, "GET", "/devices?sel=4", nil).Body.String()
	for _, m := range []string{"/devices/4/terminal?c=shell", "/devices/4/tools", "/devices/4/scripts"} {
		if !strings.Contains(html, m) {
			t.Errorf("panel without %q for a technician", m)
		}
	}
}

// TestAncienOngletRedirige: ?tab= (0.6) answers 301 to the sheet's page;
// an unknown value leads to the Overview; rights first.
func TestAncienOngletRedirige(t *testing.T) {
	_, mux := parc(t)
	for tab, veut := range map[string]string{
		"console2":         "/devices/4/terminal?c=console2",
		"network":          "/devices/4/network",
		"equipment":        "/devices/4",
		"%22%3E%3Cx%3E":    "/devices/4",
		"console1%2F..%2F": "/devices/4",
	} {
		w := faire(t, mux, lea, "GET", "/devices/4?tab="+tab, nil)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != veut {
			t.Errorf("?tab=%s : %d %q, veut %q", tab, w.Code, w.Header().Get("Location"), veut)
		}
	}
	if w := faire(t, mux, marcNord, "GET", "/devices/2?tab=network", nil); w.Code != 404 {
		t.Errorf("autre site : %d", w.Code)
	}
}

// TestApercuConnexionsNomAffiche: the Overview shows the displayed name of
// each connection (chosen, otherwise read, otherwise "Console N") and, for
// whoever can act, rename, revert to the read name, remove an address and
// add one (under elevation).
func TestApercuConnexionsNomAffiche(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (4, 'ssh', '192.0.2.10', 2222, 1)`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{
		`<span class="pn">SW-CLINIQUE</span>`, "console 1 · nom lu sur l&#39;invite", `<span class="pn">Console 2</span>`, "console 2 · pas de réponse",
		`<span class="pn">192.0.2.10</span>`, `<span class="mono">ssh 192.0.2.10:2222</span>`,
		`action="/devices/4/connections/console:console1/name"`, `name="nom" value="SW-CLINIQUE"`,
		`href="/devices/4/terminal?c=console1">Ouvrir</a>`,
	} {
		if !strings.Contains(html, m) {
			t.Errorf("aperçu sans %q", m)
		}
	}
	// Removing an SSH address: adresses.gerer right (M1); declaring it:
	// adresses.gerer or ssh.declare, which the shipped Technician group has.
	if m := "/connections/ssh:192.0.2.10/retire"; strings.Contains(html, m) {
		t.Errorf("technicienne : %q proposé", m)
	}
	if !strings.Contains(html, `action="/devices/4/connections/ssh" data-elevation`) {
		t.Error("technicienne : déclaration d'une adresse SSH absente")
	}
	sans := *lea
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.SSHDeclare)
	if h := faire(t, mux, &sans, "GET", "/devices/4", nil).Body.String(); strings.Contains(h, `action="/devices/4/connections/ssh"`) {
		t.Error("sans ssh.declare : déclaration d'une adresse SSH proposée")
	}
	html = faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{`action="/devices/4/connections/ssh:192.0.2.10/retire" data-elevation`,
		`action="/devices/4/connections/ssh" data-elevation`, "Ajouter une adresse SSH"} {
		if !strings.Contains(html, m) {
			t.Errorf("admin, aperçu sans %q", m)
		}
	}
	if strings.Contains(html, "/name/reset") {
		t.Error("revenir au nom lu sans nom choisi")
	}
	d.DB.Exec(`UPDATE ports_console SET nom_choisi = 'Coeur' WHERE boitier_id = 4 AND port_id = 'console1'`)
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `<span class="pn">Coeur</span>`) || !strings.Contains(html, `action="/devices/4/connections/console:console1/name/reset"`) || strings.Contains(html, "console 1 · nom lu") {
		t.Errorf("nom choisi :\n%s", html)
	}
	// Marc sees Relais-03 (Bureau, default site) and acts on it.
	html = faire(t, mux, marcNord, "GET", "/devices/3", nil).Body.String()
	if !strings.Contains(html, `action="/devices/3/connections/ssh"`) || !strings.Contains(html, "Aucune connexion") {
		t.Errorf("Marc, Relais-03 :\n%s", html)
	}
}

// TestAjouterBoitierInchange: the add page stays the 0.6 one, reserved for
// the admin.
func TestAjouterBoitierInchange(t *testing.T) {
	_, mux := parc(t)
	html := faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	for _, m := range []string{`action="/devices/new"`, `name="nom"`, `name="site_id"`, "Générer le code d&#39;appairage"} {
		if !strings.Contains(html, m) {
			t.Errorf("ajout sans %q", m)
		}
	}
	if w := faire(t, mux, lea, "GET", "/devices/new", nil); w.Code != 403 {
		t.Errorf("technicien : %d", w.Code)
	}
}

func TestFicheBoitierAutreSite(t *testing.T) {
	_, mux := parc(t)
	for _, chemin := range []string{"/devices/2", "/devices/2?tab=network", "/devices/99", "/devices/abc"} {
		if w := faire(t, mux, marcNord, "GET", chemin, nil); w.Code != 404 {
			t.Errorf("%s : code %d", chemin, w.Code)
		} else if strings.Contains(w.Body.String(), "Relais-02") || strings.Contains(w.Body.String(), "Cabinet Est") {
			t.Errorf("%s : fuite", chemin)
		}
	}
	if w := faire(t, mux, marcNord, "GET", "/devices/4", nil); w.Code != 200 {
		t.Errorf("Relais-04 : code %d", w.Code)
	}
}

func TestDeplacerBoitier(t *testing.T) {
	d, mux := parc(t)
	if w := faire(t, mux, lea, "POST", "/devices/4/site", url.Values{"site_id": {"2"}}); w.Code != 403 {
		t.Fatalf("technicien : code %d", w.Code)
	}
	w := faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {"2"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/4" {
		t.Fatalf("admin : code %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	var site int64
	d.DB.QueryRow(`SELECT site_id FROM boitiers WHERE id = 4`).Scan(&site)
	if site != 2 {
		t.Errorf("site_id = %d", site)
	}
	var fermees, ouvertes int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = 4 AND site_id = 1 AND au IS NOT NULL`).Scan(&fermees)
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = 4 AND site_id = 2 AND au IS NULL`).Scan(&ouvertes)
	if fermees != 1 || ouvertes != 1 {
		t.Errorf("historique : %d fermée(s), %d ouverte(s)", fermees, ouvertes)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'devices.audit.moved' AND detail = 'Cabinet Est' AND acteur_id = 1 AND boitier_id = 4`).Scan(&n)
	if n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	// No more "Sans site": refused, like an unknown site; nothing changes.
	for _, v := range []string{"", "99", "x"} {
		if w := faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {v}}); w.Code != 400 {
			t.Errorf("site %q : code %d", v, w.Code)
		}
	}
	d.DB.QueryRow(`SELECT site_id FROM boitiers WHERE id = 4`).Scan(&site)
	if site != 2 {
		t.Errorf("après refus : site_id = %d", site)
	}
	// From the Bureau to a client.
	if w := faire(t, mux, admin, "POST", "/devices/3/site", url.Values{"site_id": {"1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Bureau → Clinique Nord : %d", w.Code)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = 3 AND ((site_id = 9 AND au IS NOT NULL) OR (site_id = 1 AND au IS NULL))`).Scan(&n)
	if n != 2 {
		t.Errorf("historique Bureau → Clinique Nord : %d", n)
	}
}

var formatCode = regexp.MustCompile(`^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{4}-[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{4}$`)

func TestCodeAppairage(t *testing.T) {
	d, mux := parc(t)
	if w := faire(t, mux, lea, "GET", "/devices/new", nil); w.Code != 403 {
		t.Errorf("technicien GET : code %d", w.Code)
	}
	if w := faire(t, mux, lea, "POST", "/devices/new", url.Values{"nom": {"Relais-06"}}); w.Code != 403 {
		t.Errorf("technicien POST : code %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/devices/new", strings.NewReader(url.Values{"nom": {"Relais-06"}, "site_id": {"1"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "hub.exemple.fr"
	d.Cfg.ProxiesFiables = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	r.RemoteAddr = "203.0.113.2:5000"
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), "fr"))
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	html := w.Body.String()
	m := regexp.MustCompile(`class="code">([^<]+)<`).FindStringSubmatch(html)
	if m == nil {
		t.Fatalf("code absent de la page")
	}
	code := m[1]
	if !formatCode.MatchString(code) {
		t.Fatalf("format du code : %q", code)
	}
	if !strings.Contains(html, "relais-agent appairer --hub https://hub.exemple.fr --code "+code) {
		t.Error("commande d'appairage absente")
	}
	if strings.Contains(html, "install.sh") {
		t.Error("ligne install.sh affichée")
	}
	// Hub reached over http:// (test bench): the command carries the option
	// without which the agent refuses (F3, v1 audit).
	r = httptest.NewRequest("POST", "/devices/new", strings.NewReader(url.Values{"nom": {"Relais-07"}, "site_id": {"1"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "127.0.0.1:8470"
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), "fr"))
	if html := w.Body.String(); !strings.Contains(html, "relais-agent appairer --hub http://127.0.0.1:8470 --insecure-http --code ") {
		t.Error("commande d'appairage en http:// sans --insecure-http")
	}
	// RELAIS_PUBLIC_URL set: the command uses it, whatever the request's host,
	// and never with --insecure-http if it is https.
	d.Cfg.URLPublique = "https://relais.example.com"
	t.Cleanup(func() { d.Cfg.URLPublique = "" })
	r = httptest.NewRequest("POST", "/devices/new", strings.NewReader(url.Values{"nom": {"Relais-08"}, "site_id": {"1"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "127.0.0.1:8470"
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), "fr"))
	if html := w.Body.String(); !strings.Contains(html, "relais-agent appairer --hub https://relais.example.com --code ") ||
		strings.Contains(html, "--insecure-http") {
		t.Error("commande d'appairage hors RELAIS_PUBLIC_URL, ou avec --insecure-http")
	}
	var nom string
	var site, expire int64
	err := d.DB.QueryRow(`SELECT nom, site_id, expire_le FROM codes_appairage WHERE code_hash = ?`,
		store.HashJeton(agentproto.NormaliserCode(code))).Scan(&nom, &site, &expire)
	if err != nil {
		t.Fatal(err)
	}
	if nom != "Relais-06" || site != 1 {
		t.Errorf("code en base : %q, site %d", nom, site)
	}
	if ecart := time.Until(time.Unix(expire, 0)) - 24*time.Hour; ecart > time.Minute || ecart < -time.Minute {
		t.Errorf("expiration décalée de %v", ecart)
	}
	// The list of pending codes includes the new one, without the code in
	// clear.
	html = faire(t, mux, admin, "GET", "/devices/new", nil).Body.String()
	if !strings.Contains(html, "Relais-06") || !strings.Contains(html, "en attente") {
		t.Error("code en attente absent de la liste")
	}
	if strings.Contains(html, code) {
		t.Error("code en clair réaffiché")
	}
}

func TestCodeAppairageNomPris(t *testing.T) {
	d, mux := parc(t)
	for _, nom := range []string{"Relais-04", ""} {
		w := faire(t, mux, admin, "POST", "/devices/new", url.Values{"nom": {nom}})
		if w.Code != 200 || strings.Contains(w.Body.String(), `class="code"`) {
			t.Errorf("nom %q : code %d, code généré", nom, w.Code)
		}
	}
	if _, _, err := CreerCodeAppairage(t.Context(), d, "Relais-06", nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CreerCodeAppairage(t.Context(), d, "Relais-06", nil, 1); err != ErrNomPris {
		t.Errorf("second code pour Relais-06 : %v", err)
	}
	w := faire(t, mux, admin, "POST", "/devices/new", url.Values{"nom": {"Relais-06"}})
	if !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Error("message de nom pris absent")
	}
}

// TestCompteurParc: the rail's counter counts the visible, non-revoked
// boxes, online and offline.
func TestCompteurParc(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	requete := func(u *app.Utilisateur) *http.Request {
		return apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/devices", nil), u), "fr")
	}
	if p := Compteur(d)(requete(marcNord)); p != (ui.CompteBoitiers{EnLigne: 1, HorsLigne: 1}) {
		t.Errorf("Marc (Clinique Nord) : %+v", p)
	}
	if p := Compteur(d)(requete(admin)); p != (ui.CompteBoitiers{EnLigne: 1, HorsLigne: 2}) {
		t.Errorf("admin : %+v", p)
	}
	d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 3`)
	if p := Compteur(d)(requete(admin)); p != (ui.CompteBoitiers{EnLigne: 1, HorsLigne: 1}) {
		t.Errorf("admin, Relais-03 révoqué : %+v", p)
	}
	ancienne := ui.CompterBoitiers
	ui.CompterBoitiers = Compteur(d)
	t.Cleanup(func() { ui.CompterBoitiers = ancienne })
	html := faire(t, mux, marcNord, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `<a class="parc" href="/devices?f=off"`) || strings.Contains(html, `class="unit`) {
		t.Error("fiche : compteur du parc absent ou baie rendue")
	}
}

func TestURLHubProtoDeConfiance(t *testing.T) {
	fiables := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	for _, c := range []struct {
		nom, distante, proto string
		tls                  bool
		attendu              string
	}{
		{"en-tête forgé ignoré", "192.0.2.10:5000", "https", false, "http://relais.example.com"},
		{"en-tête forgé ne rétrograde pas TLS", "192.0.2.10:5000", "http", true, "https://relais.example.com"},
		{"proxy de confiance", "203.0.113.2:5000", "https", false, "https://relais.example.com"},
		{"proxy de confiance, sans en-tête", "203.0.113.2:5000", "", false, "http://relais.example.com"},
	} {
		r := httptest.NewRequest("GET", "/devices/new", nil)
		r.Host = "relais.example.com"
		r.RemoteAddr = c.distante
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if u := urlHub(r, fiables); u != c.attendu {
			t.Errorf("%s : %q, attendu %q", c.nom, u, c.attendu)
		}
	}
}

// TestParcLangues: the fleet and the sheet follow the request's language.
func TestParcLangues(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 3)
	for langue, attendus := range map[string][]string{
		"en": {"Devices", "Add a device", "Console 2", "All sites", "Overview"},
		"es": {"Equipos", "Añadir un equipo", "Consola 2", "Todos los sitios", "Resumen"},
		"fr": {"Boîtiers", "Ajouter un boîtier", "Console 2", "Tous les sites", "Aperçu"},
	} {
		r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/devices", nil), admin), langue)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		html := w.Body.String()
		r = apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/devices/3", nil), admin), langue)
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		html += w.Body.String()
		for _, m := range attendus {
			if !strings.Contains(html, m) {
				t.Errorf("%s : %q absent", langue, m)
			}
		}
	}
}

// TestRevocationRetirePair: revoking removes the peer, closes the
// connection, logs, publishes boitier.revoque; the token is then refused.
func TestRevocationRetirePair(t *testing.T) {
	d, mux := parc(t)
	tun := d.Tunnel.(*apptest.FauxTunnel)
	tun.EstActif = true
	tun.Pairs[4] = netip.MustParseAddr("10.77.0.14")
	enLigne(d, 4)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	const jeton = "jeton-de-relais-04"
	if _, err := d.DB.Exec(`UPDATE boitiers SET jeton_hash = ? WHERE id = 4`, store.HashJeton(jeton)); err != nil {
		t.Fatal(err)
	}

	// Without the second button, nothing is revoked.
	if w := faire(t, mux, admin, "POST", "/devices/4/revoke", url.Values{}); w.Code != http.StatusBadRequest {
		t.Fatalf("sans confirmation : code %d", w.Code)
	}
	var revoque sql.NullInt64
	d.DB.QueryRow(`SELECT revoque_le FROM boitiers WHERE id = 4`).Scan(&revoque)
	if revoque.Valid {
		t.Fatal("révoqué sans confirmation")
	}

	w := faire(t, mux, admin, "POST", "/devices/4/revoke", url.Values{"confirm": {"1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("code %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	var jetonHash string
	d.DB.QueryRow(`SELECT revoque_le, jeton_hash FROM boitiers WHERE id = 4`).Scan(&revoque, &jetonHash)
	if !revoque.Valid || jetonHash != store.HashJeton(jeton) {
		t.Fatalf("revoque_le %v, jeton_hash modifié : %v", revoque, jetonHash != store.HashJeton(jeton))
	}
	if _, ok := tun.Pairs[4]; ok || len(tun.Retires) != 1 || tun.Retires[0] != 4 {
		t.Fatalf("pair non retiré : pairs %v, retirés %v", tun.Pairs, tun.Retires)
	}
	if f := d.Agents.(*apptest.FauxAgents).Fermes; len(f) != 1 || f[0] != 4 {
		t.Fatalf("connexion non fermée : %v", f)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'devices.audit.revoked' AND acteur_id = 1 AND boitier_id = 4`).Scan(&n)
	if n != 1 {
		t.Fatalf("journal : %d ligne(s)", n)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.BoitierRevoque || e.BoitierID == nil || *e.BoitierID != 4 || e.Detail["nom"] != "Relais-04" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("boitier.revoque non publié")
	}

	// New connection of the agent: 401.
	r := httptest.NewRequest("GET", "/agent/v1", nil)
	r.Header.Set("Authorization", "Bearer "+jeton)
	rec := httptest.NewRecorder()
	passerelle.New(d).HandlerAgents().ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("connexion après révocation : code %d", rec.Code)
	}
	// The box leaves the fleet; a second revocation finds nothing.
	if w := faire(t, mux, admin, "GET", "/devices", nil); strings.Contains(w.Body.String(), "Relais-04") {
		t.Error("boîtier révoqué encore au parc")
	}
	if w := faire(t, mux, admin, "POST", "/devices/4/revoke", url.Values{"confirm": {"1"}}); w.Code != http.StatusNotFound {
		t.Errorf("seconde révocation : code %d", w.Code)
	}
}

func TestRevocationTechnicien(t *testing.T) {
	d, mux := parc(t)
	if w := faire(t, mux, lea, "POST", "/devices/4/revoke", url.Values{"confirm": {"1"}}); w.Code != http.StatusForbidden {
		t.Fatalf("code %d", w.Code)
	}
	var revoque sql.NullInt64
	d.DB.QueryRow(`SELECT revoque_le FROM boitiers WHERE id = 4`).Scan(&revoque)
	if revoque.Valid {
		t.Fatal("révoqué par un technicien")
	}
}

// TestFicheBoutonRevoquer: the admin sees Revoke and its confirmation, not
// the technician.
func TestFicheBoutonRevoquer(t *testing.T) {
	_, mux := parc(t)
	b := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(b, `action="/devices/4/revoke"`) || !strings.Contains(b, `name="confirm" value="1"`) || !strings.Contains(b, "Confirmer la révocation") {
		t.Errorf("fiche admin sans révocation : %.600s", b)
	}
	if b := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(b, "/revoke") {
		t.Error("révocation proposée à un technicien")
	}
}

func TestDeplacementPublie(t *testing.T) {
	d, mux := parc(t)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {"2"}})
	select {
	case e := <-recus:
		if e.Type != evenements.BoitierDeplace || e.BoitierID == nil || *e.BoitierID != 4 || e.Detail["site"] != "Cabinet Est" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("boitier.deplace non publié")
	}
}

// TestFicheProfilEtPretAPartir: the status strip states the active
// profile and its state; the "Prêt à partir" card states what is missing.
func TestFicheProfilEtPretAPartir(t *testing.T) {
	d, mux := parc(t)
	if _, err := d.DB.Exec(`UPDATE boitiers SET profil_actif = 'DHCP', profil_etat = 'retour', profil_etat_le = 1 WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	corps := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	for _, attendu := range []string{
		`Profil réseau <b>DHCP <span class="badge ko">revenu au précédent</span></b>`,
		`Prêt à partir<span class="r"><span class="badge ko">non</span>`, "<div><span>Tunnel</span><span>inactif</span></div>",
		"<div><span>Profils réseau</span><span>aucun</span></div>", "<div><span>Prévu à l&#39;arrivée</span><span>aucun</span></div>",
		"<div><span>Réglages du hub</span>",
	} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("fiche : %q absent", attendu)
		}
	}
	if strings.Contains(corps, "<div><span>Site</span><span>aucun</span></div>") {
		t.Error("site signalé manquant sur un boîtier qui en a un")
	}
}

// TestFicheWifiGestion: the Overview shows the wanted management Wi‑Fi;
// the admin chooses the box's override (elevation).
func TestFicheWifiGestion(t *testing.T) {
	d, mux := parc(t)
	corps := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	for _, attendu := range []string{"Wi‑Fi de gestion", `action="/devices/4/wifi" data-elevation`, `<option value="" selected>Réglage global (activé)</option>`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("fiche admin : %q absent", attendu)
		}
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET wifi_gestion = 0, wifi_desactive = 1 WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	corps = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(corps, "désactivé sur ce boîtier") || strings.Contains(corps, `action="/devices/4/wifi"`) {
		t.Errorf("fiche technicien :\n%s", corps)
	}
	corps = faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(corps, `<option value="0" selected>`) {
		t.Errorf("surcharge non choisie :\n%s", corps)
	}
}

// TestFicheOngletsShellOutils: the sheet leads to the box's terminal and
// tools for whoever sees its site; the technician of another site does not
// get the sheet.
func TestFicheOngletsShellOutils(t *testing.T) {
	_, mux := parc(t)
	for _, u := range []*app.Utilisateur{admin, lea, marcNord} {
		html := faire(t, mux, u, "GET", "/devices/4", nil).Body.String()
		for _, m := range []string{`href="/devices/4/terminal"`, `href="/devices/4/tools"`, ">Terminal<", ">Outils<"} {
			if !strings.Contains(html, m) {
				t.Errorf("%s : fiche sans %q", u.Nom, m)
			}
		}
	}
	if w := faire(t, mux, marcNord, "GET", "/devices/2", nil); w.Code != 404 || strings.Contains(w.Body.String(), "/devices/2/terminal") {
		t.Errorf("autre site : %d", w.Code)
	}
}

// TestFicheAgentTropAncien: a 0.3.1 agent carries the "to update" badge
// stating what it lacks. A "dev" agent (built without -ldflags) is
// considered recent.
func TestFicheAgentTropAncien(t *testing.T) {
	d, mux := parc(t)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 4`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `Agent <b>0.3.1 <span class="badge up" title="En 0.4.0 : shell et outils indisponibles">à mettre à jour</span></b>`) {
		t.Errorf("fiche, agent 0.3.1 :\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = 'dev' WHERE id = 4`)
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if strings.Contains(html, "à mettre à jour") {
		t.Errorf("fiche, agent dev :\n%s", html)
	}
}

// TestFicheTransport: online, the sheet states which way the agent goes,
// the tunnel or the HTTPS fallback; offline, since when.
func TestFicheTransport(t *testing.T) {
	d, mux := parc(t)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "secours HTTPS") || !strings.Contains(html, `<span class="dot off"></span>Hors ligne · vu `) {
		t.Error("hors ligne : liaison affichée")
	}
	enLigne(d, 4)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `<span class="dot ok"></span>En ligne · secours HTTPS`) {
		t.Errorf("secours : liaison absente\n%s", html)
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.ParTunnel[4] = true
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, "En ligne · tunnel") || strings.Contains(html, "secours HTTPS") {
		t.Errorf("tunnel : liaison absente\n%s", html)
	}
}

// TestFicheLiensJalon6: no more link to the devices (0.7 redesign);
// "Préparer une opération" only for whoever can act on its site (default
// site: every technician).
func TestFicheLiensJalon6(t *testing.T) {
	_, mux := parc(t)
	for _, c := range []struct {
		u        *app.Utilisateur
		boitier  string
		preparer bool
	}{
		{marcNord, "4", true}, {marcNord, "3", true}, {admin, "3", true}, {lea, "2", true},
	} {
		html := faire(t, mux, c.u, "GET", "/devices/"+c.boitier, nil).Body.String()
		if strings.Contains(html, "/equipment") {
			t.Errorf("%s, boîtier %s : lien vers l'inventaire", c.u.Nom, c.boitier)
		}
		if got := strings.Contains(html, `href="/operations/new?device=`+c.boitier+`"`); got != c.preparer {
			t.Errorf("%s, boîtier %s : Préparer %v, attendu %v", c.u.Nom, c.boitier, got, c.preparer)
		}
	}
}

// TestFicheReafficheAdresseRefusee: the sheet redisplayed after a refused
// SSH address (connexions.AfficherFiche) keeps the input, form open, field
// marked, with the error.
func TestFicheReafficheAdresseRefusee(t *testing.T) {
	_, _ = parc(t)
	if connexions.AfficherFiche == nil {
		t.Fatal("AfficherFiche non posée par Register")
	}
	r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("POST", "/devices/4/connections/ssh", nil), admin), "fr")
	w := httptest.NewRecorder()
	connexions.AfficherFiche(w, r, 4, http.StatusUnprocessableEntity, "Adresse refusée", map[string]string{"adresse": "sw-acces-01", "port": "2222"})
	html := w.Body.String()
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("code %d", w.Code)
	}
	for _, m := range []string{`<details class="conf" style="margin-top:10px" open>`, `value="sw-acces-01" aria-invalid="true"`,
		`name="port" value="2222"`, `<span class="badge ko">Adresse refusée</span>`, `<span class="pn">SW-CLINIQUE</span>`} {
		if !strings.Contains(html, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
}

// TestBoxPageDeclaresTelnet: whoever may declare an SSH address may
// declare a telnet one (port 23 by default, under elevation); a refused
// telnet input reopens the telnet form, not the SSH one.
func TestBoxPageDeclaresTelnet(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (4, 'telnet', '192.0.2.30', 23, 1)`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{`action="/devices/4/connections/telnet" data-elevation`, "Ajouter une adresse telnet", `name="port" value="23"`,
		`<span class="mono">telnet 192.0.2.30:23</span>`} {
		if !strings.Contains(html, m) {
			t.Errorf("page without %q", m)
		}
	}
	if strings.Contains(html, `<p class="muted">`) {
		t.Error(`<p class="muted"> on the page`)
	}
	sans := *lea
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.SSHDeclare)
	if h := faire(t, mux, &sans, "GET", "/devices/4", nil).Body.String(); strings.Contains(h, `action="/devices/4/connections/telnet"`) {
		t.Error("without ssh.declare: telnet declaration offered")
	}
	r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("POST", "/devices/4/connections/telnet", nil), admin), "fr")
	w := httptest.NewRecorder()
	connexions.AfficherFiche(w, r, 4, http.StatusUnprocessableEntity, "Adresse refusée", map[string]string{"adresse": "sw-acces-01", "port": "2323", "type": "telnet"})
	html = w.Body.String()
	ssh, telnet, ok := strings.Cut(html, `action="/devices/4/connections/telnet"`)
	if !ok {
		t.Fatalf("no telnet form:\n%s", html)
	}
	if strings.Contains(ssh, "sw-acces-01") || strings.Contains(ssh, `style="margin-top:10px" open>`+"<summary class=\"btn sm\">Ajouter une adresse SSH") {
		t.Error("the SSH form holds the telnet input")
	}
	for _, m := range []string{`value="sw-acces-01" aria-invalid="true"`, `name="port" value="2323"`} {
		if !strings.Contains(telnet, m) {
			t.Errorf("telnet form without %q", m)
		}
	}
	if !strings.Contains(ssh, `<details class="conf" style="margin-top:10px" open><summary class="btn sm">Ajouter une adresse telnet`) {
		t.Errorf("telnet form not open:\n%s", ssh)
	}
}

// A box moved to another site leaves the scans it ran on the old site
// there: the new site starts without a survey until the box scans again.
func TestMoveLeavesScanOnOldSite(t *testing.T) {
	d, mux := parc(t)
	brut, _ := json.Marshal(agentproto.ResultatOutil{Hotes: []agentproto.HoteScan{{IP: "192.168.1.20"}}})
	sealed, err := d.Cles.Sceller(brut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le, resultat) VALUES ('o-old', 4, 'scan', '{"profil":"ports-courants","cible":"192.168.1.0/24"}', 200, 210, ?)`, sealed); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, ok, err := outils.DernierReleve(ctx, d, 1, "192.168.1.0/24"); err != nil || !ok {
		t.Fatalf("before the move: ok %v, err %v", ok, err)
	}
	if w := faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {"2"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("move: code %d", w.Code)
	}
	if v, ok, err := outils.DernierReleve(ctx, d, 2, "192.168.1.0/24"); err != nil || ok {
		t.Errorf("new site shows the old site's scan: %+v, err %v", v, err)
	}
	if _, ok, err := outils.DerniersPorts(ctx, d, 2, "192.168.1.0/24"); err != nil || ok {
		t.Errorf("new site shows the old site's ports: ok %v, err %v", ok, err)
	}
	if _, ok, err := outils.DernierReleve(ctx, d, 1, "192.168.1.0/24"); err != nil || !ok {
		t.Errorf("old site lost its scan: ok %v, err %v", ok, err)
	}
}
