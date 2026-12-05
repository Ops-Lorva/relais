package boitiers

import (
	"crypto/tls"
	"database/sql"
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
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	lea      = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", TousSites: true}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Sites: []int64{1}}
)

// parc prépare : Clinique Nord (1), Cabinet Est (2) ; Relais-04 sur
// Clinique Nord avec deux ports (console1 répond, nom lu SW-CLINIQUE ;
// console2 muet), Relais-02 sur Cabinet Est sans port, Relais-03 sans site.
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
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel, reseau_json, vu_le, cree_le) VALUES
			(4, 'Relais-04', 1, '10.77.0.14', '{"profil":"Siège","adresses":["192.0.2.3/24","198.51.100.3/24"],"passerelle":"192.0.2.1","voisin":{"nom":"SW-SIEGE-01","port":"Gi1/0/12","protocole":"cdp"}}', ` + strconv.FormatInt(maintenant, 10) + `, 0),
			(2, 'Relais-02', 2, '10.77.0.3', NULL, 0, 0),
			(3, 'Relais-03', NULL, '10.77.0.4', NULL, 0, 0)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (4, 1, 100), (2, 2, 100), (3, NULL, 100)`,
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
	for _, m := range []string{"1 · SW-CLINIQUE", "2 · pas de réponse", "192.0.2.3/24 · Siège", "Clinique Nord", `href="/devices/new"`} {
		if !strings.Contains(html, m) {
			t.Errorf("parc sans %q", m)
		}
	}
	// En ligne d'abord, puis par nom.
	i3, i2, i4 := strings.Index(html, "Relais-03"), strings.Index(html, "Relais-02"), strings.Index(html, "Relais-04")
	if !(i3 < i2 && i2 < i4) {
		t.Errorf("ordre : 03=%d 02=%d 04=%d", i3, i2, i4)
	}
	if strings.Contains(faire(t, mux, lea, "GET", "/devices", nil).Body.String(), `href="/devices/new"`) {
		t.Error("technicien : bouton Ajouter visible")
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

func TestFicheAfficheTerminal(t *testing.T) {
	d, mux := parc(t)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if strings.Contains(html, "data-terminal") {
		t.Error("hors ligne : terminal affiché")
	}
	if !strings.Contains(html, "hors ligne") {
		t.Error("hors ligne : badge absent")
	}
	enLigne(d, 4)
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{"data-terminal", `data-boitier="4"`, `data-port="console1"`, "data-etat",
		`data-action="main"`, `data-action="rendre"`, `data-action="break"`,
		"/static/vendor/xterm/xterm.css", "/static/vendor/xterm/xterm.js", "/static/vendor/xterm/addon-fit.js", "/static/js/terminal.js",
		"Relais-04 · Clinique Nord", "10.77.0.14", "FOC2741X0AB · 9600 bauds",
		"Console 1 · SW-CLINIQUE", `href="/sessions?device=4"`, `data-reconnect="Reconnecter"`, `data-closed="Session fermée"`} {
		if !strings.Contains(html, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	html = faire(t, mux, lea, "GET", "/devices/4?tab=console2", nil).Body.String()
	if !strings.Contains(html, `data-port="console2"`) {
		t.Error("onglet console2 : mauvais port")
	}
	html = faire(t, mux, lea, "GET", "/devices/4?tab=network", nil).Body.String()
	if strings.Contains(html, "data-terminal") {
		t.Error("onglet réseau : terminal affiché")
	}
	for _, m := range []string{"Siège", "198.51.100.3/24", "192.0.2.1", "SW-SIEGE-01"} {
		if !strings.Contains(html, m) {
			t.Errorf("réseau sans %q", m)
		}
	}
	// L'ancien onglet « Équipements » (0.6) mène à la fiche (refonte 0.7).
	if w := faire(t, mux, lea, "GET", "/devices/4?tab=equipment", nil); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/devices/4" {
		t.Errorf("?tab=equipment : %d %q", w.Code, w.Header().Get("Location"))
	}
	if strings.Contains(html, "C9200L") || strings.Contains(html, "/equipment") {
		t.Error("fiche avec un reste d'inventaire")
	}
}

func TestCablePortMuet(t *testing.T) {
	_, mux := parc(t)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	sub := html[strings.Index(html, `class="subtabs"`):]
	if !strings.Contains(sub, `class="cab on"`) || !strings.Contains(sub, `class="cab idle"`) {
		t.Errorf("onglets sans les câbles attendus : %.400s", sub)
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
	// Vers « Sans site ».
	faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {""}})
	var nul bool
	d.DB.QueryRow(`SELECT site_id IS NULL FROM boitiers WHERE id = 4`).Scan(&nul)
	if !nul {
		t.Error("sans site : site_id non nul")
	}
	// Site inconnu : rien ne change.
	if w := faire(t, mux, admin, "POST", "/devices/4/site", url.Values{"site_id": {"99"}}); w.Code != 400 {
		t.Errorf("site inconnu : code %d", w.Code)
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
	// La liste des codes en attente reprend le nouveau, sans le code en clair.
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

func TestBaie(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/devices", nil), marcNord), "fr")
	unites := Baie(d)(r)
	if len(unites) != 2 {
		t.Fatalf("%d unités : %+v", len(unites), unites)
	}
	u4, u3 := unites[0], unites[1]
	if u4.Nom != "Relais-04" || u4.Presence != "ok" || u4.Sous != "Clinique Nord · 2 consoles" ||
		len(u4.Ports) != 2 || u4.Ports[0] != "repond" || u4.Ports[1] != "muet" || u4.Selection {
		t.Errorf("Relais-04 : %+v", u4)
	}
	if u3.Nom != "Relais-03" || u3.Presence != "off" || u3.Sous != "Sans site" || len(u3.Ports) != 0 {
		t.Errorf("Relais-03 : %+v", u3)
	}
	// Un seul port, nom lu : ce nom ; l'unité de la fiche est sélectionnée.
	d.DB.Exec(`UPDATE ports_console SET adaptateur = 0 WHERE port_id = 'console2'`)
	ancienne := ui.Baie
	ui.Baie = Baie(d)
	t.Cleanup(func() { ui.Baie = ancienne })
	html := faire(t, mux, marcNord, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, "Clinique Nord · SW-CLINIQUE") || !strings.Contains(html, `class="unit sel"`) {
		t.Error("baie de la fiche : modèle ou sélection absent")
	}
	if strings.Contains(faire(t, mux, marcNord, "GET", "/devices", nil).Body.String(), `class="unit sel"`) {
		t.Error("parc : une unité sélectionnée")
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

// TestOngletAnglais : l'onglet de la fiche se choisit par ?tab= (network
// ou l'ID du port) ; les liens de la fiche l'utilisent ; l'ancien ?onglet=
// n'est plus lu. Plus d'onglet « Équipements » (refonte 0.7) ;
// ?tab=equipment mène à la fiche (301).
func TestOngletAnglais(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	html := faire(t, mux, lea, "GET", "/devices/4?tab=network", nil).Body.String()
	if strings.Contains(html, "data-terminal") || !strings.Contains(html, "SW-SIEGE-01") {
		t.Error("?tab=network : onglet réseau absent")
	}
	for _, m := range []string{`href="/devices/4?tab=console1"`, `href="/devices/4?tab=network"`, `href="/sessions?device=4"`} {
		if !strings.Contains(html, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(html, "onglet=") || strings.Contains(html, "tab=equipment") || strings.Contains(html, "/equipment") {
		t.Error("lien en ?onglet=, ?tab=equipment ou /equipment restant")
	}
	if w := faire(t, mux, lea, "GET", "/devices/4?tab=equipment", nil); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/devices/4" {
		t.Errorf("?tab=equipment : %d %q", w.Code, w.Header().Get("Location"))
	}
	html = faire(t, mux, lea, "GET", "/devices/4?tab=console2", nil).Body.String()
	if !strings.Contains(html, `data-port="console2"`) {
		t.Error("?tab=console2 : mauvais port")
	}
	html = faire(t, mux, lea, "GET", "/devices/4?onglet=reseau", nil).Body.String()
	if !strings.Contains(html, `data-port="console1"`) {
		t.Error("?onglet= encore lu")
	}
}

// TestParcLangues : le parc et la fiche suivent la langue de la requête.
func TestParcLangues(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 3)
	for langue, attendus := range map[string][]string{
		"en": {"Devices", "Add a device", "2 · no response", "No site"},
		"es": {"Equipos", "Añadir un equipo", "2 · sin respuesta", "Sin sitio"},
		"fr": {"Boîtiers", "Ajouter un boîtier", "2 · pas de réponse", "Sans site"},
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

// TestRevocationRetirePair : révoquer retire le pair, ferme la connexion,
// journalise, publie boitier.revoque ; le jeton est ensuite refusé.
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

	// Sans le second bouton, rien n'est révoqué.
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

	// Nouvelle connexion de l'agent : 401.
	r := httptest.NewRequest("GET", "/agent/v1", nil)
	r.Header.Set("Authorization", "Bearer "+jeton)
	rec := httptest.NewRecorder()
	passerelle.New(d).HandlerAgents().ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("connexion après révocation : code %d", rec.Code)
	}
	// Le boîtier quitte le parc ; une seconde révocation ne trouve rien.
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

// TestFicheBoutonRevoquer : l'admin voit Révoquer et sa confirmation, pas
// le technicien.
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

func TestFicheProfilEtPretAPartir(t *testing.T) {
	d, mux := parc(t)
	if _, err := d.DB.Exec(`UPDATE boitiers SET profil_actif = 'DHCP', profil_etat = 'retour', profil_etat_le = 1 WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	corps := faire(t, mux, lea, "GET", "/devices/4?tab=network", nil).Body.String()
	for _, attendu := range []string{
		"Profil actif", "DHCP", "revenu au précédent", `href="/devices/4/profiles"`,
		"Pas encore prêt à partir", "Tunnel inactif", "Aucun profil réseau", "Aucun profil prévu",
	} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("fiche : %q absent", attendu)
		}
	}
	if strings.Contains(corps, "Aucun site choisi") {
		t.Error("site signalé manquant sur un boîtier qui en a un")
	}
	corps = faire(t, mux, lea, "GET", "/devices", nil).Body.String()
	if !strings.Contains(corps, "<th>Profil</th>") || !strings.Contains(corps, "revenu au précédent") || strings.Contains(corps, "prêt à partir</span>") {
		t.Errorf("parc :\n%s", corps)
	}
}

// TestFicheWifiGestion : la fiche montre le Wi‑Fi de gestion remonté et
// voulu ; l'admin choisit la surcharge du boîtier (élévation).
func TestFicheWifiGestion(t *testing.T) {
	d, mux := parc(t)
	corps := faire(t, mux, admin, "GET", "/devices/4?tab=network", nil).Body.String()
	for _, attendu := range []string{"Wi‑Fi de gestion", `action="/devices/4/wifi" data-elevation`, `<option value="" selected>Réglage global (activé)</option>`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("fiche admin : %q absent", attendu)
		}
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET wifi_gestion = 0, wifi_desactive = 1 WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	corps = faire(t, mux, lea, "GET", "/devices/4?tab=network", nil).Body.String()
	if !strings.Contains(corps, "désactivé sur ce boîtier") || strings.Contains(corps, `action="/devices/4/wifi"`) {
		t.Errorf("fiche technicien :\n%s", corps)
	}
	corps = faire(t, mux, admin, "GET", "/devices/4?tab=network", nil).Body.String()
	if !strings.Contains(corps, `<option value="0" selected>`) {
		t.Errorf("surcharge non choisie :\n%s", corps)
	}
}

// TestFicheOngletsShellOutils : la fiche mène au shell et aux outils du
// boîtier, pages servies par leurs paquets, pour qui voit son site ; le
// technicien d'un autre site n'a pas la fiche.
func TestFicheOngletsShellOutils(t *testing.T) {
	_, mux := parc(t)
	for _, u := range []*app.Utilisateur{admin, lea, marcNord} {
		html := faire(t, mux, u, "GET", "/devices/4", nil).Body.String()
		for _, m := range []string{`href="/devices/4/shell"`, `href="/devices/4/tools"`, ">Shell<", ">Outils<"} {
			if !strings.Contains(html, m) {
				t.Errorf("%s : fiche sans %q", u.Nom, m)
			}
		}
	}
	if w := faire(t, mux, marcNord, "GET", "/devices/2", nil); w.Code != 404 || strings.Contains(w.Body.String(), "/devices/2/shell") {
		t.Errorf("autre site : %d", w.Code)
	}
}

// TestFicheAgentTropAncien : un agent 0.3.1 ne sert ni le shell ni les
// outils ; la fiche ne les propose pas et dit de mettre l'agent à jour.
// Un agent « dev » (compilé sans -ldflags) est tenu pour récent.
func TestFicheAgentTropAncien(t *testing.T) {
	d, mux := parc(t)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 4`)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if strings.Contains(html, `href="/devices/4/shell"`) || strings.Contains(html, `href="/devices/4/tools"`) || !strings.Contains(html, "mettre à jour en 0.4.0") {
		t.Errorf("fiche, agent 0.3.1 :\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = 'dev' WHERE id = 4`)
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, `href="/devices/4/shell"`) || strings.Contains(html, "0.4.0") {
		t.Errorf("fiche, agent dev :\n%s", html)
	}
}

// TestFicheTransport : en ligne, la fiche dit par où passe l'agent, le
// tunnel ou le secours HTTPS ; hors ligne, rien.
func TestFicheTransport(t *testing.T) {
	d, mux := parc(t)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "secours HTTPS") || strings.Contains(html, "Liaison") {
		t.Error("hors ligne : liaison affichée")
	}
	enLigne(d, 4)
	html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, "Liaison <b>secours HTTPS</b>") {
		t.Errorf("secours : liaison absente\n%s", html)
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.ParTunnel[4] = true
	html = faire(t, mux, lea, "GET", "/devices/4", nil).Body.String()
	if !strings.Contains(html, "Liaison <b>tunnel</b>") || strings.Contains(html, "secours HTTPS") {
		t.Errorf("tunnel : liaison absente\n%s", html)
	}
}

// TestFicheLiensJalon6 : la fiche mène aux opérations du boîtier, plus
// aux équipements (refonte 0.7) ; « Préparer une opération » pour qui peut agir sur son site
// seulement (boîtier sans site : admin seulement).
func TestFicheLiensJalon6(t *testing.T) {
	_, mux := parc(t)
	for _, c := range []struct {
		u        *app.Utilisateur
		boitier  string
		preparer bool
	}{
		{marcNord, "4", true}, {marcNord, "3", false}, {admin, "3", true}, {lea, "2", true},
	} {
		html := faire(t, mux, c.u, "GET", "/devices/"+c.boitier, nil).Body.String()
		if strings.Contains(html, "/equipment") {
			t.Errorf("%s, boîtier %s : lien vers l'inventaire", c.u.Nom, c.boitier)
		}
		for _, l := range []string{`href="/operations?device=` + c.boitier + `"`} {
			if strings.Count(html, l) != 1 {
				t.Errorf("%s, boîtier %s : %s présent %d fois, une attendue", c.u.Nom, c.boitier, l, strings.Count(html, l))
			}
		}
		if got := strings.Contains(html, `href="/operations/new?device=`+c.boitier+`"`); got != c.preparer {
			t.Errorf("%s, boîtier %s : Préparer %v, attendu %v", c.u.Nom, c.boitier, got, c.preparer)
		}
	}
}
