package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
)

// clientHub is a hub with a default site, three customer sites, a box,
// credentials and documentation on site 10, an admin (1), a technician
// limited to site 10 (2) and a client account (30) granted sites 10 and
// 11. envoyer sends a request with the session of the given account.
func clientHub(t *testing.T) (*app.Deps, func(methode, chemin string, form url.Values, compte int64) *httptest.ResponseRecorder) {
	t.Helper()
	d := apptest.Deps(t)
	h := Nouveau(d, passerelle.New(d))
	apptest.SiteParDefaut(t, d.DB, 1, "Bureau")
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (10, 'Site A'), (11, 'Site B'), (12, 'Site C')`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 10)`,
		`INSERT INTO identifiants (id, nom, portee, site_id, mdp, cree_le, modifie_le) VALUES (7, 'Accès switch', 'site', 10, x'01', 1, 1)`,
		`INSERT INTO identifiants (id, nom, portee, site_id, mdp, cree_le, modifie_le) VALUES (8, 'Clé Wi-Fi invités', 'site', 10, x'01', 1, 1)`,
		`INSERT INTO site_reseaux (id, site_id, nom, vlan, sous_reseau, note, cree_le, modifie_le) VALUES (3, 10, 'LAN bureaux', 10, '192.168.10.0/24', 'note réseau', 1, 1)`,
		`INSERT INTO site_wifi (id, site_id, ssid, reseau_id, securite, identifiant_id, cree_le, modifie_le) VALUES (4, 10, 'Invites', 3, 'wpa2', 8, 1, 1)`,
		`INSERT INTO site_baies (id, site_id, nom, hauteur, cree_le, modifie_le) VALUES (2, 10, 'Baie 1', 42, 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, adresse, identifiant_id, note, cree_le, modifie_le) VALUES (5, 10, 'SW-CORE', 'switch', '192.168.10.2', 7, 'note switch', 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, cree_le, modifie_le) VALUES (6, 12, 'SW-AUTRE', 'switch', 1, 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (1, 'admin@example.test', 'Admin', 'admin', 1, 'x', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (2, 'tech@example.test', 'Tech', 'technicien', 0, 'x', 1)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 10)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, client) VALUES (30, 'client@example.test', 'Client Un', 'technicien', 0, 'x', 1, 1)`,
		`INSERT INTO client_sites (user_id, site_id, granted_at) VALUES (30, 10, 1), (30, 11, 1)`,
		`UPDATE sites SET adresse = '12 rue des Essais', contact = 'Accueil 01 02 03 04 05', notes = 'note interne du site' WHERE id = 10`,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (4, 'Groupe Nord', 1)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (4, 10, 1)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (1, 10, 100)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	for _, id := range []int64{1, 2, 30} {
		if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES (?, ?, ?, ?, 'ok')`,
			store.HashJeton("jeton-"+strconv.FormatInt(id, 10)), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	return d, func(methode, chemin string, form url.Values, compte int64) *httptest.ResponseRecorder {
		var r *http.Request
		if form != nil {
			r = httptest.NewRequest(methode, chemin, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			r = httptest.NewRequest(methode, chemin, nil)
		}
		if compte != 0 {
			r.AddCookie(&http.Cookie{Name: "relais_session", Value: "jeton-" + strconv.FormatInt(compte, 10)})
		}
		return servir(h, r)
	}
}

// A client reaches the documentation and topology of its sites, read
// only, and nothing else: every other area answers 404, routes added
// later included.
func TestClientAllowListThroughTheRouter(t *testing.T) {
	_, envoyer := clientHub(t)
	for _, c := range []string{
		"/sites", "/sites/10", "/sites/11", "/sites/10/networks", "/sites/10/networks/3", "/sites/10/equipment", "/sites/10/equipment/5",
		"/sites/10/racks", "/sites/10/racks/2", "/sites/10/topology", "/sites/11/networks", "/sites/11/topology",
		"/account/security", "/account/preferences",
	} {
		if w := envoyer("GET", c, nil, 30); w.Code != http.StatusOK {
			t.Errorf("client GET %s : %d", c, w.Code)
		}
	}
	interdits := []struct{ methode, chemin string }{
		{"GET", "/sites/12/networks"}, {"GET", "/sites/12/topology"}, {"GET", "/sites/12/equipment/6"},
		{"GET", "/sites/1/networks"}, {"GET", "/sites/1/topology"},
		{"GET", "/sites/12"}, {"GET", "/sites/1"}, {"GET", "/sites/10/"}, {"POST", "/sites/10"}, {"GET", "/sites/10/edit"}, {"POST", "/sites/10/edit"},
		{"GET", "/sites/010"}, {"GET", "/sites/10/credentials"}, {"GET", "/sites/10/credentials/7"},
		{"POST", "/sites/10/credentials/7/reveal"}, {"GET", "/credentials"},
		{"GET", "/sites/10/files"}, {"GET", "/sites/10/access"}, {"GET", "/sites/10/profiles"},
		{"GET", "/sites/10/export.xlsx"}, {"POST", "/sites/10/export.xlsx"},
		{"GET", "/sites/10/networks/new"}, {"GET", "/sites/10/networks/3/edit"}, {"GET", "/sites/10/wifi/4"},
		{"GET", "/sites/10/networks/3/survey/schedule"}, {"GET", "/sites/10/racks/batch"},
		{"POST", "/sites/10/networks/new"}, {"POST", "/sites/10/networks/3"}, {"POST", "/sites/10/networks/3/retire"},
		{"POST", "/sites/10/networks/3/survey/create"}, {"POST", "/sites/10/equipment/new"}, {"POST", "/sites/10/equipment/5"},
		{"POST", "/sites/10/equipment/5/ports"}, {"POST", "/sites/10/racks/new"}, {"POST", "/sites/10/racks/2/place"},
		{"POST", "/sites/10/wifi/new"}, {"POST", "/sites/10/clients"},
		{"GET", "/sites/groups"}, {"GET", "/sites/search"}, {"GET", "/sites/new"},
		{"GET", "/devices/1"}, {"GET", "/devices/1/terminal"}, {"GET", "/devices/1/shell"}, {"GET", "/devices/1/web"},
		{"GET", "/devices/1/tools"}, {"GET", "/devices/1/scripts"}, {"GET", "/devices/1/network"}, {"GET", "/ws/terminal"}, {"GET", "/ws/web"},
		{"POST", "/devices/1/tools/scan"},
		{"GET", "/scripts"}, {"GET", "/operations"}, {"GET", "/executions"}, {"GET", "/configs"}, {"GET", "/equipment"},
		{"GET", "/library"}, {"GET", "/sessions"}, {"GET", "/audit"}, {"GET", "/activity/requests"},
		{"GET", "/settings/users"}, {"GET", "/settings/users/30"}, {"GET", "/settings/rights"}, {"GET", "/settings/devices"},
		{"GET", "/settings/notifications"}, {"GET", "/settings/data"},
		{"GET", "/account/field"}, {"GET", "/profile/ssh-config"}, {"GET", "/profile/notifications"},
		{"POST", "/profile/keys"}, {"POST", "/profile/pin"}, {"POST", "/profile/identifier"},
		{"POST", "/profile/api-keys"}, {"POST", "/profile/ssh-config/token"},
		{"POST", "/users/30"}, {"POST", "/users/2/disable"},
		{"GET", "/a/route/added/later"}, {"POST", "/a/route/added/later"},
	}
	for _, x := range interdits {
		if w := envoyer(x.methode, x.chemin, url.Values{}, 30); w.Code != http.StatusNotFound {
			t.Errorf("client %s %s : %d", x.methode, x.chemin, w.Code)
		}
	}
	// A technician of site 10 still reaches its pages.
	for _, c := range []string{"/sites/10", "/sites/10/access", "/devices/1"} {
		if w := envoyer("GET", c, nil, 2); w.Code != http.StatusOK {
			t.Errorf("technician GET %s : %d", c, w.Code)
		}
	}
}

// Home: the list of its sites with several, the documentation of its
// site with one; the landing page of the others sends it home too.
func TestClientHome(t *testing.T) {
	d, envoyer := clientHub(t)
	for _, c := range []string{"/", "/devices"} {
		if w := envoyer("GET", c, nil, 30); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites" {
			t.Errorf("client GET %s : %d %q", c, w.Code, w.Header().Get("Location"))
		}
	}
	if _, err := d.DB.Exec(`UPDATE client_sites SET revoked_at = 2 WHERE user_id = 30 AND site_id = 11`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("GET", "/", nil, 30); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/10" {
		t.Errorf("client with one site, GET / : %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := envoyer("GET", "/sites/11/networks", nil, 30); w.Code != http.StatusNotFound {
		t.Errorf("revoked site: %d", w.Code)
	}
	if w := envoyer("GET", "/sites/10/networks", nil, 30); w.Code != http.StatusOK {
		t.Errorf("kept site: %d", w.Code)
	}
}

// What a client reads leaks no credential, box, other site or other
// area: neither in the page, nor in the navigation, nor in the header.
func TestClientPagesLeakNothing(t *testing.T) {
	_, envoyer := clientHub(t)
	pages := map[string]string{}
	for _, c := range []string{"/sites", "/sites/10", "/sites/11", "/sites/10/networks", "/sites/10/networks/3", "/sites/10/equipment",
		"/sites/10/equipment/5", "/sites/10/racks", "/sites/10/racks/2", "/sites/10/topology", "/account/security", "/account/preferences"} {
		w := envoyer("GET", c, nil, 30)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s : %d", c, w.Code)
		}
		pages[c] = w.Body.String()
	}
	for c, corps := range pages {
		for _, interdit := range []string{"Accès switch", "Clé Wi-Fi invités", "data-reveler", "/credentials", "Relais-01",
			"/devices", "/files", "/access", "/profiles", "export.xlsx", "Site C", "Bureau", "/library", "/scripts",
			"/sessions", "/settings", "/account/field", "/sites/groups", "/edit", "/new", "identifiant_nom", `name="identifiant"`,
			"note interne du site", "Groupe Nord", "/terminal", "vue=releve"} {
			if strings.Contains(corps, interdit) {
				t.Errorf("%s shows %q", c, interdit)
			}
		}
	}
	for _, attendu := range []string{"Site A", "Site B", `href="/sites/10"`, `href="/sites/11"`} {
		if !strings.Contains(pages["/sites"], attendu) {
			t.Errorf("site list without %q", attendu)
		}
	}
	// The Overview: documentation summary and location, first tab.
	for _, attendu := range []string{"12 rue des Essais", "Accueil 01 02 03 04 05", "LAN bureaux", `href="/sites/10/networks"`, `href="/sites/10/equipment"`, `href="/sites/10/racks"`} {
		if !strings.Contains(pages["/sites/10"], attendu) {
			t.Errorf("Overview without %q", attendu)
		}
	}
	if o := pages["/sites/10/networks"]; !strings.Contains(o, `href="/sites/10"`) || strings.Index(o, `href="/sites/10"`) > strings.Index(o, `href="/sites/10/networks"`) {
		t.Error("Overview is not the first tab of a client")
	}
	// A technician still sees boxes, groups, notes and history there.
	tech := envoyer("GET", "/sites/10", nil, 1).Body.String()
	for _, attendu := range []string{"Relais-01", "Groupe Nord", "note interne du site", "/edit"} {
		if !strings.Contains(tech, attendu) {
			t.Errorf("admin Overview without %q", attendu)
		}
	}
	for c, attendu := range map[string]string{
		"/sites/10/networks":    "Invites",
		"/sites/10/networks/3":  "note réseau",
		"/sites/10/equipment/5": "note switch",
		"/sites/10/racks/2":     "Baie 1",
	} {
		if !strings.Contains(pages[c], attendu) {
			t.Errorf("%s without %q", c, attendu)
		}
	}
	// A technician still sees the credential on the device sheet.
	if c := envoyer("GET", "/sites/10/equipment/5", nil, 2).Body.String(); !strings.Contains(c, "Accès switch") {
		t.Error("technician no longer sees the credential's name")
	}
}

// Client accounts stay out of the technicians' screens: Users list,
// technician rows of the Access tabs, access counters.
func TestClientNotMixedWithTechnicians(t *testing.T) {
	_, envoyer := clientHub(t)
	if c := envoyer("GET", "/settings/users", nil, 1).Body.String(); strings.Contains(c, "client@example.test") || strings.Contains(c, "Client Un") {
		t.Error("client in the Users list")
	}
	if w := envoyer("GET", "/settings/users/30", nil, 1); w.Code != http.StatusNotFound {
		t.Errorf("client's user sheet: %d", w.Code)
	}
	for _, x := range []struct{ chemin string }{{"/users/30"}, {"/users/30/disable"}, {"/users/30/invite"}} {
		if w := envoyer("POST", x.chemin, url.Values{"nom": {"X"}, "groupe": {"1"}}, 1); w.Code != http.StatusNotFound {
			t.Errorf("admin POST %s on a client: %d", x.chemin, w.Code)
		}
	}
	// Default site: "all technicians", never the client.
	c := envoyer("GET", "/sites/1/access", nil, 1).Body.String()
	if strings.Contains(c, "Client Un") {
		t.Error("client among the default site's technicians")
	}
	// Site 10: the client is in the Clients section, not among the technicians.
	c = envoyer("GET", "/sites/10/access", nil, 1).Body.String()
	tech, clients, _ := strings.Cut(c, `id="clients"`)
	if strings.Contains(tech, "Client Un") || !strings.Contains(clients, "client@example.test") {
		t.Error("client row of the Access tab")
	}
}

// Inviting a client from a site's Accès tab: e-mail only, with the right
// to manage users; the invitation creates a client account bound to that
// site, which the invitee completes (name, password) without being able
// to change its role or its sites; an e-mail already a client gets the
// site added, a technician's or an admin's is refused.
func TestClientInvitationFromAccessTab(t *testing.T) {
	d, envoyer := clientHub(t)
	compter := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Without the right: refused, and no form.
	if w := envoyer("POST", "/sites/10/clients", url.Values{"email": {"nouveau@example.test"}}, 2); w.Code != http.StatusForbidden {
		t.Errorf("technician invites a client: %d", w.Code)
	}
	if c := envoyer("GET", "/sites/10/access", nil, 2).Body.String(); strings.Contains(c, `action="/sites/10/clients"`) {
		t.Error("invitation form without the right")
	}
	if c := envoyer("GET", "/sites/10/access", nil, 1).Body.String(); !strings.Contains(c, `action="/sites/10/clients"`) {
		t.Error("no invitation form for the admin")
	}
	if w := envoyer("POST", "/sites/11/clients", url.Values{"email": {"pas une adresse"}}, 1); w.Code != http.StatusBadRequest {
		t.Errorf("invalid address: %d", w.Code)
	}
	// E-mail only: a client account bound to site 11, and the link shown
	// once (no SMTP here).
	w := envoyer("POST", "/sites/11/clients", url.Values{"email": {" Nouveau@Example.test "}, "role": {"admin"}, "groupe": {"1"}}, 1)
	if w.Code != http.StatusOK {
		t.Fatalf("invitation: %d", w.Code)
	}
	var id int64
	var client, tous int
	var role string
	if err := d.DB.QueryRow(`SELECT id, client, role, tous_sites FROM utilisateurs WHERE email = 'nouveau@example.test'`).Scan(&id, &client, &role, &tous); err != nil {
		t.Fatal(err)
	}
	if client != 1 || role != "technicien" || tous != 0 {
		t.Errorf("invited account: client %d role %s all sites %d", client, role, tous)
	}
	if n := compter(`SELECT COUNT(*) FROM client_sites_current WHERE user_id = ?`, id); n != 1 || compter(`SELECT COUNT(*) FROM client_sites_current WHERE user_id = ? AND site_id = 11`, id) != 1 {
		t.Errorf("sites of the invited client: %d", n)
	}
	if compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.client_site_granted' AND detail LIKE '%nouveau@example.test%'`) != 1 ||
		compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.invitation_sent' AND detail LIKE '%nouveau@example.test%'`) != 1 {
		t.Error("invitation not in the journal")
	}
	lien := regexp.MustCompile(`/invite/([A-Za-z0-9_-]+)`).FindStringSubmatch(w.Body.String())
	if lien == nil {
		t.Fatal("no invitation link shown")
	}
	// The client is listed in the Clients section of site 11 only.
	if c := envoyer("GET", "/sites/11/access", nil, 1).Body.String(); !strings.Contains(c, "nouveau@example.test") {
		t.Error("invited client not in the Clients section")
	}
	if c := envoyer("GET", "/sites/10/access", nil, 1).Body.String(); strings.Contains(c, "nouveau@example.test") {
		t.Error("invited client on another site's Accès tab")
	}
	// The invitation asks for a name; what else is posted changes nothing.
	if c := envoyer("GET", lien[0], nil, 0).Body.String(); !strings.Contains(c, `name="nom"`) {
		t.Error("the client's invitation does not ask for a name")
	}
	if w := envoyer("POST", lien[0], url.Values{"mot_de_passe": {"un mot de passe long"}, "confirmation": {"un mot de passe long"}}, 0); w.Code != http.StatusBadRequest {
		t.Errorf("invitation accepted without a name: %d", w.Code)
	}
	form := url.Values{"nom": {"Nouveau Client"}, "mot_de_passe": {"un mot de passe long"}, "confirmation": {"un mot de passe long"},
		"role": {"admin"}, "groupe": {"1"}, "tous_sites": {"1"}, "site": {"12"}, "client": {"0"}, "email": {"autre@example.test"}}
	if w := envoyer("POST", lien[0], form, 0); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
		t.Fatalf("invitation accepted: %d %q", w.Code, w.Header().Get("Location"))
	}
	var nom, email string
	var groupe sql.NullInt64
	if err := d.DB.QueryRow(`SELECT nom, email, client, role, tous_sites, groupe_droits_id FROM utilisateurs WHERE id = ?`, id).Scan(&nom, &email, &client, &role, &tous, &groupe); err != nil {
		t.Fatal(err)
	}
	if nom != "Nouveau Client" || email != "nouveau@example.test" || client != 1 || role != "technicien" || tous != 0 || groupe.Valid {
		t.Errorf("accepted account: %s %s client %d role %s all %d group %v", nom, email, client, role, tous, groupe)
	}
	u, _, err := auth.UtilisateurActif(context.Background(), d, id)
	if err != nil || !u.IsClient() || len(u.ClientSites) != 1 || u.ClientSites[0] != 11 || len(u.Sites) != 0 || len(u.Droits) != 0 {
		t.Errorf("accepted client loaded as %+v %v", u, err)
	}
	// An e-mail already a client: site 12 added to the same account, no new
	// invitation for an active account.
	invitations := compter(`SELECT COUNT(*) FROM invitations`)
	if w := envoyer("POST", "/sites/12/clients", url.Values{"email": {"client@example.test"}}, 1); w.Code != http.StatusOK {
		t.Fatalf("existing client invited: %d", w.Code)
	}
	if compter(`SELECT COUNT(*) FROM utilisateurs WHERE email = 'client@example.test'`) != 1 || compter(`SELECT COUNT(*) FROM invitations`) != invitations {
		t.Error("existing client: new account or new invitation")
	}
	if compter(`SELECT COUNT(*) FROM client_sites_current WHERE user_id = 30`) != 3 {
		t.Error("site 12 not granted to the existing client")
	}
	if w := envoyer("GET", "/sites/12/networks", nil, 30); w.Code != http.StatusOK {
		t.Errorf("client reads its new site: %d", w.Code)
	}
	// A technician's or an admin's e-mail: refused, the account unchanged.
	for _, e := range []string{"tech@example.test", "admin@example.test"} {
		if w := envoyer("POST", "/sites/11/clients", url.Values{"email": {e}}, 1); w.Code != http.StatusConflict {
			t.Errorf("%s invited as a client: %d", e, w.Code)
		}
		if compter(`SELECT COUNT(*) FROM utilisateurs WHERE email = ? AND client = 0`, e) != 1 ||
			compter(`SELECT COUNT(*) FROM client_sites cs JOIN utilisateurs u ON u.id = cs.user_id WHERE u.email = ?`, e) != 0 {
			t.Errorf("%s changed", e)
		}
	}
	// Removing a client from site 12 keeps its other sites.
	if w := envoyer("POST", "/sites/12/clients/30/revoke", url.Values{}, 2); w.Code != http.StatusForbidden {
		t.Errorf("technician removes a client: %d", w.Code)
	}
	if w := envoyer("POST", "/sites/12/clients/30/revoke", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatalf("remove from site 12: %d", w.Code)
	}
	if compter(`SELECT COUNT(*) FROM client_sites_current WHERE user_id = 30`) != 2 || compter(`SELECT COUNT(*) FROM client_sites WHERE user_id = 30 AND site_id = 12`) != 1 {
		t.Error("revocation: other sites or history lost")
	}
	if compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.client_site_revoked'`) != 1 {
		t.Error("revocation not in the journal")
	}
	if w := envoyer("GET", "/sites/12/networks", nil, 30); w.Code != http.StatusNotFound {
		t.Errorf("revoked site still open: %d", w.Code)
	}
	if w := envoyer("GET", "/sites/10/networks", nil, 30); w.Code != http.StatusOK {
		t.Errorf("kept site closed: %d", w.Code)
	}
	// A client removed from its last site is removed: closed, its address
	// free again, the row kept; inviting the address again starts from a new
	// account.
	if w := envoyer("POST", "/sites/11/clients/"+strconv.FormatInt(id, 10)+"/revoke", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatalf("remove from the last site: %d", w.Code)
	}
	if compter(`SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND actif = 0 AND client = 1 AND email = 'nouveau@example.test#removed-' || id`, id) != 1 {
		t.Error("client without a site not removed")
	}
	if compter(`SELECT COUNT(*) FROM sessions_web WHERE utilisateur_id = ? AND expire_le > unixepoch()`, id) != 0 {
		t.Error("removed client keeps a session")
	}
	if compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.client_removed'`) != 1 {
		t.Error("removal not in the journal")
	}
	if compter(`SELECT COUNT(*) FROM utilisateurs WHERE id = 30 AND actif = 1 AND email = 'client@example.test'`) != 1 {
		t.Error("client with sites left touched")
	}
	if w := envoyer("POST", "/sites/11/clients", url.Values{"email": {"nouveau@example.test"}}, 1); w.Code != http.StatusOK {
		t.Fatalf("removed client invited again: %d", w.Code)
	}
	if compter(`SELECT COUNT(*) FROM utilisateurs WHERE email = 'nouveau@example.test' AND client = 1 AND actif = 1 AND id <> ?`, id) != 1 {
		t.Error("invited again: no new account")
	}
	// Site 12's tab no longer acts on it; the others still do.
	if w := envoyer("POST", "/sites/12/clients/30/disable", url.Values{}, 1); w.Code != http.StatusNotFound {
		t.Errorf("disable from a site not granted: %d", w.Code)
	}
	if w := envoyer("POST", "/sites/10/clients/2/disable", url.Values{}, 1); w.Code != http.StatusNotFound {
		t.Errorf("a technician disabled from the Clients section: %d", w.Code)
	}
	if w := envoyer("POST", "/sites/10/clients/30/disable", url.Values{}, 1); w.Code != http.StatusOK || compter(`SELECT actif FROM utilisateurs WHERE id = 30`) != 0 {
		t.Errorf("disable: %d", w.Code)
	}
	if w := envoyer("GET", "/sites/10/networks", nil, 30); w.Code == http.StatusOK {
		t.Error("disabled client still reads")
	}
	if w := envoyer("POST", "/sites/10/clients/30/enable", url.Values{}, 1); w.Code != http.StatusOK || compter(`SELECT actif FROM utilisateurs WHERE id = 30`) != 1 {
		t.Errorf("enable: %d", w.Code)
	}
}

// A client whose session awaits its second factor reaches the
// verification page like anyone else, and still nothing of the hub.
func TestClientSecondFactorStep(t *testing.T) {
	d, envoyer := clientHub(t)
	if _, err := d.DB.Exec(`UPDATE sessions_web SET etat = 'deuxfa' WHERE utilisateur_id = 30`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("GET", "/login/verify", nil, 30); w.Code != http.StatusOK {
		t.Errorf("client GET /login/verify: %d", w.Code)
	}
	if w := envoyer("POST", "/login/verify", url.Values{"code": {"000000"}}, 30); w.Code == http.StatusNotFound {
		t.Errorf("client POST /login/verify: %d", w.Code)
	}
	for _, c := range []string{"/sites/10/networks", "/sites", "/sites/10/credentials"} {
		if w := envoyer("GET", c, nil, 30); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/verify" {
			t.Errorf("client awaiting its second factor, GET %s: %d %q", c, w.Code, w.Header().Get("Location"))
		}
	}
}

// A client's invitation tells it which site's documentation it gets and
// who gives it, in the language chosen on the Access tab (the inviter's by
// default), which also becomes its interface language; a re-sent
// invitation keeps it. A technician's invitation is unchanged.
func TestClientInvitationMail(t *testing.T) {
	d, envoyer := clientHub(t)
	withSMTP(t, d)
	d.Cfg.URLPublique = "https://relais.example.test"
	if c := envoyer("GET", "/sites/11/access", nil, 1).Body.String(); !strings.Contains(c, `name="langue"`) || !strings.Contains(c, `<option value="fr" selected>`) {
		t.Error("no language select, French by default, on the invitation form")
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if c := envoyer("GET", "/sites/11/access", nil, 1).Body.String(); !strings.Contains(c, `<option value="en" selected>`) {
		t.Error("the inviter's language is not the default")
	}
	attendus := map[string]struct{ sujet, texte, bouton, expiration string }{
		"fr": {"Accès à la documentation de Site B", "Bonjour,\n\nAdmin vous donne accès à la documentation du site Site B. Ouvrez ce lien pour créer votre compte :",
			"Créer mon compte", "Ce lien sert une seule fois et expire dans 72 heures."},
		"en": {"Access to the Site B documentation", "Hello,\n\nAdmin gives you access to the documentation of the Site B site. Open this link to create your account:",
			"Create my account", "This link can be used once and expires in 72 hours."},
		"es": {"Acceso a la documentación de Site B", "Hola:\n\nAdmin le da acceso a la documentación del sitio Site B. Abra este enlace para crear su cuenta:",
			"Crear mi cuenta", "Este enlace solo sirve una vez y caduca en 72 horas."},
	}
	reInvite := regexp.MustCompile(`https://relais\.example\.test/invite/[A-Za-z0-9_-]+`)
	verifier := func(m queuedMail, langue string) {
		t.Helper()
		a := attendus[langue]
		if m.Evenement != "invitation" || m.Sujet != a.sujet || !strings.HasPrefix(m.Texte, a.texte+"\n\n") || !reInvite.MatchString(m.Texte) ||
			!strings.Contains(m.Texte, a.expiration) || !strings.Contains(m.HTML, a.bouton) || !reInvite.MatchString(m.HTML) {
			t.Errorf("%s client invitation:\n%q\n%q", langue, m.Sujet, m.Texte)
		}
		if strings.Contains(m.Texte, "Relais. ") || strings.Contains(m.Texte, m.A) {
			t.Errorf("%s client invitation reads as a technician's: %q", langue, m.Texte)
		}
	}
	for _, langue := range []string{"fr", "en", "es"} {
		email := "new-" + langue + "@example.test"
		if w := envoyer("POST", "/sites/11/clients", url.Values{"email": {email}, "langue": {langue}}, 1); w.Code != http.StatusOK {
			t.Fatalf("%s invitation: %d", langue, w.Code)
		}
		var stockee string
		d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE email = ?`, email).Scan(&stockee)
		if stockee != langue {
			t.Errorf("%s client stored in %q", langue, stockee)
		}
		mails := queuedMails(t, d)
		if m := mails[len(mails)-1]; m.A != email {
			t.Errorf("mail to %s", m.A)
		} else {
			verifier(m, langue)
		}
	}
	// No language given, or an unknown one: the inviter's (English now).
	envoyer("POST", "/sites/11/clients", url.Values{"email": {"new-default@example.test"}, "langue": {"xx"}}, 1)
	mails := queuedMails(t, d)
	verifier(mails[len(mails)-1], "en")
	// Re-sent: in the stored language, whatever the inviter's.
	var id int64
	d.DB.QueryRow(`SELECT id FROM utilisateurs WHERE email = 'new-es@example.test'`).Scan(&id)
	if w := envoyer("POST", "/sites/11/clients/"+strconv.FormatInt(id, 10)+"/invite", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatalf("re-sent: %d", w.Code)
	}
	mails = queuedMails(t, d)
	verifier(mails[len(mails)-1], "es")
	// A technician's invitation: unchanged.
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'fr' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	// Creating an account is elevated: the admin's session as if opened by
	// passkey.
	if _, err := d.DB.Exec(`UPDATE sessions_web SET facteur = 'passkey' WHERE utilisateur_id = 1`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@example.test"}, "role": {"technicien"}, "acces": {"tous"}}, 1); w.Code != http.StatusOK {
		t.Fatalf("technician invitation: %d", w.Code)
	}
	mails = queuedMails(t, d)
	if m := mails[len(mails)-1]; m.A != "lea@example.test" || m.Sujet != "Invitation à Relais" ||
		!strings.HasPrefix(m.Texte, "Bonjour Léa,\n\nVous êtes invité à rejoindre Relais.") || !strings.Contains(m.HTML, "Choisir mon mot de passe") {
		t.Errorf("technician invitation: %q %q", m.Sujet, m.Texte)
	}
}

// An active client granted one more site is told so, in its language,
// with a button to the hub's login on RELAIS_PUBLIC_URL (none without
// it); nothing without a mail server.
func TestClientSiteGrantedMail(t *testing.T) {
	d, envoyer := clientHub(t)
	if w := envoyer("POST", "/sites/12/clients", url.Values{"email": {"client@example.test"}}, 1); w.Code != http.StatusOK {
		t.Fatalf("grant without SMTP: %d", w.Code)
	}
	if n := len(queuedMails(t, d)); n != 0 {
		t.Errorf("%d mails without SMTP", n)
	}
	if w := envoyer("POST", "/sites/12/clients/30/revoke", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	withSMTP(t, d)
	d.Cfg.URLPublique = "https://relais.example.test"
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = 30`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", "/sites/12/clients", url.Values{"email": {"client@example.test"}, "langue": {"es"}}, 1); w.Code != http.StatusOK {
		t.Fatalf("grant: %d", w.Code)
	}
	mails := queuedMails(t, d)
	if len(mails) != 1 {
		t.Fatalf("%d mails", len(mails))
	}
	m := mails[0]
	if m.A != "client@example.test" || m.Evenement != "client_site_granted" || m.Sujet != "Access to the Site C documentation" ||
		!strings.HasPrefix(m.Texte, "Admin gives you access to the documentation of the Site C site.\n\nhttps://relais.example.test/login\n\n") ||
		!strings.Contains(m.HTML, `href="https://relais.example.test/login"`) || !strings.Contains(m.HTML, "Sign in") {
		t.Errorf("grant mail: %q %q", m.Sujet, m.Texte)
	}
	var langue string
	d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE id = 30`).Scan(&langue)
	if langue != "en" {
		t.Errorf("an existing client's language changed to %s", langue)
	}
	// A site it already has: no mail.
	envoyer("POST", "/sites/12/clients", url.Values{"email": {"client@example.test"}}, 1)
	if n := len(queuedMails(t, d)); n != 1 {
		t.Errorf("%d mails after a grant it already had", n)
	}
	// Without a public URL: the mail, without any link.
	d.Cfg.URLPublique = ""
	envoyer("POST", "/sites/12/clients/30/revoke", url.Values{}, 1)
	envoyer("POST", "/sites/12/clients", url.Values{"email": {"client@example.test"}}, 1)
	mails = queuedMails(t, d)
	if m := mails[len(mails)-1]; len(mails) != 2 || strings.Contains(m.Texte+m.HTML, "http") || strings.Contains(m.HTML, "Sign in") {
		t.Errorf("grant mail without a public URL: %q", m.Texte)
	}
}
