package docsite

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hub monte les pages derrière l'authentification, avec deux sites et
// trois comptes : Bruno (administrateur), Marc (technicien du site 1) et
// Zoé (site 1, groupe sans le droit de documenter).
func hub(t *testing.T) (*app.Deps, func(methode, chemin string, f url.Values, qui string) *httptest.ResponseRecorder) {
	t.Helper()
	d := apptest.Deps(t)
	fin := time.Now().Add(time.Hour).Unix()
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Clinique Est')`,
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (50, 'Lecture', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.test', 'Bruno', 'admin', 1, 1, 'x', 1),
			(2, 'marc@exemple.test', 'Marc', 'technicien', 2, 0, 'x', 1),
			(3, 'zoe@exemple.test', 'Zoé', 'technicien', 50, 0, 'x', 1)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1), (3, 1)`,
		`INSERT INTO identifiants (id, nom, portee, site_id, cree_le, modifie_le) VALUES (7, 'Clé Wi-Fi invités', 'site', 1, 1, 1), (8, 'Clé Est', 'site', 2, 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, nom := range map[int]string{1: "bruno", 2: "marc", 3: "zoe"} {
		if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, 1, ?, 'ok', 'totp')`,
			store.HashJeton("session-"+nom), id, fin); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	Register(mux, d)
	h := auth.Middleware(d, mux)
	return d, func(methode, chemin string, f url.Values, qui string) *httptest.ResponseRecorder {
		var r *http.Request
		if f != nil {
			r = httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			r = httptest.NewRequest(methode, chemin, nil)
		}
		r.AddCookie(&http.Cookie{Name: "relais_session", Value: "session-" + qui})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestReseaux : le technicien du site documente ses réseaux ; la saisie
// est normalisée et contrôlée ; un compte sans le droit lit sans écrire ;
// un site invisible répond 404.
func TestReseaux(t *testing.T) {
	d, envoyer := hub(t)
	f := url.Values{"nom": {"Gestion"}, "vlan": {"100"}, "sous_reseau": {"10.20.0.7/22"}, "passerelle": {"10.20.0.1"},
		"dhcp_debut": {"10.20.2.1"}, "dhcp_fin": {"10.20.2.200"}, "note": {"Switchs et bornes"}}
	if w := envoyer("POST", "/sites/1/networks/new", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE site_id = 1 AND vlan = 100 AND sous_reseau = '10.20.0.0/22' AND passerelle = '10.20.0.1'`); n != 1 {
		t.Fatal("réseau non normalisé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_network_created' AND detail = 'Gestion · Clinique Nord'`); n != 1 {
		t.Error("journal de la création")
	}
	corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String()
	for _, m := range []string{"Gestion", "10.20.0.0/22", "1022 adresses", "10.20.2.1 – 10.20.2.200", `href="/sites/1/networks/1"`, `href="/sites/1/networks/new"`, `class="on" href="/sites/1/networks"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	// Saisies refusées : le formulaire revient en 400, rien n'est écrit.
	for cas, g := range map[string]url.Values{
		"nom":         {"nom": {" "}},
		"vlan":        {"nom": {"x"}, "vlan": {"5000"}},
		"vlan texte":  {"nom": {"x"}, "vlan": {"dix"}},
		"sous-réseau": {"nom": {"x"}, "sous_reseau": {"10.20.0.0"}},
		"passerelle":  {"nom": {"x"}, "sous_reseau": {"10.20.0.0/22"}, "passerelle": {"10.30.0.1"}},
		"dhcp seul":   {"nom": {"x"}, "dhcp_debut": {"10.20.0.5"}},
		"dhcp ordre":  {"nom": {"x"}, "dhcp_debut": {"10.20.0.9"}, "dhcp_fin": {"10.20.0.5"}},
	} {
		if w := envoyer("POST", "/sites/1/networks/new", g, "marc"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `class="badge ko"`) {
			t.Errorf("%s : %d", cas, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_reseaux`); n != 1 {
		t.Errorf("%d réseau(x) après les refus", n)
	}
	// Modification, puis lecture par un compte sans le droit.
	f.Set("nom", "Management")
	if w := envoyer("POST", "/sites/1/networks/1", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("modification : %d", w.Code)
	}
	corps = envoyer("GET", "/sites/1/networks", nil, "zoe").Body.String()
	if !strings.Contains(corps, "Management") || strings.Contains(corps, "/networks/new") || strings.Contains(corps, `href="/sites/1/networks/1"`) {
		t.Errorf("lecture seule :\n%s", corps)
	}
	for _, c := range []struct{ methode, chemin string }{{"GET", "/sites/1/networks/new"}, {"GET", "/sites/1/networks/1"},
		{"POST", "/sites/1/networks/new"}, {"POST", "/sites/1/networks/1"}, {"POST", "/sites/1/networks/1/retire"}, {"POST", "/sites/1/wifi/new"}} {
		if w := envoyer(c.methode, c.chemin, url.Values{"nom": {"x"}, "ssid": {"x"}}, "zoe"); w.Code != http.StatusForbidden {
			t.Errorf("sans le droit, %s %s : %d", c.methode, c.chemin, w.Code)
		}
	}
	// Site invisible, ou réseau d'un autre site : 404.
	for _, c := range []string{"/sites/2/networks", "/sites/2/networks/new", "/sites/9/networks"} {
		if w := envoyer("GET", c, nil, "marc"); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", c, w.Code)
		}
	}
	if w := envoyer("POST", "/sites/2/networks/1", f, "bruno"); w.Code != http.StatusNotFound {
		t.Errorf("réseau par l'adresse d'un autre site : %d", w.Code)
	}
	// Retrait : la ligne reste, la liste ne la montre plus.
	if w := envoyer("POST", "/sites/1/networks/1/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE retire_le IS NOT NULL`); n != 1 {
		t.Error("ligne du réseau retiré")
	}
	if corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String(); strings.Contains(corps, "Management") {
		t.Error("réseau retiré encore listé")
	}
}

// TestWifi : un Wi-Fi se rattache à un réseau et à un identifiant du même
// site ; retirer le réseau le laisse, sans réseau.
func TestWifi(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Invités"}, "vlan": {"105"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	f := url.Values{"ssid": {"Clinique-Invités"}, "reseau": {"1"}, "securite": {"wpa2"}, "identifiant": {"7"}}
	if w := envoyer("POST", "/sites/1/wifi/new", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String()
	for _, m := range []string{"Clinique-Invités", "WPA2 personnel", "Clé Wi-Fi invités", `href="/sites/1/wifi/1"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	corps = envoyer("GET", "/sites/1/wifi/1", nil, "marc").Body.String()
	if !strings.Contains(corps, `<option value="7" selected>`) || !strings.Contains(corps, `<option value="wpa2" selected>`) || strings.Contains(corps, "Clé Est") {
		t.Errorf("fiche :\n%s", corps)
	}
	// Identifiant d'un autre site, réseau inconnu, sécurité inconnue : 400.
	for cas, g := range map[string]url.Values{
		"identifiant": {"ssid": {"x"}, "identifiant": {"8"}},
		"réseau":      {"ssid": {"x"}, "reseau": {"99"}},
		"sécurité":    {"ssid": {"x"}, "securite": {"wep"}},
		"ssid":        {"ssid": {""}},
	} {
		if w := envoyer("POST", "/sites/1/wifi/new", g, "bruno"); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", cas, w.Code)
		}
	}
	if w := envoyer("POST", "/sites/1/networks/1/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_wifi WHERE retire_le IS NULL AND reseau_id IS NULL`); n != 1 {
		t.Error("Wi-Fi après le retrait de son réseau")
	}
	if w := envoyer("POST", "/sites/1/wifi/1/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther || compter(t, d, `SELECT COUNT(*) FROM site_wifi WHERE retire_le IS NULL`) != 0 {
		t.Errorf("retrait du Wi-Fi : %d", w.Code)
	}
}
