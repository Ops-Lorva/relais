package docsite

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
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
	f := url.Values{"nom": {"Gestion"}, "vlan": {"100"}, "sous_reseau": {"10.60.0.7/22"}, "passerelle": {"10.60.0.1"},
		"dhcp_debut": {"10.60.2.1"}, "dhcp_fin": {"10.60.2.200"}, "note": {"Switchs et bornes"}}
	if w := envoyer("POST", "/sites/1/networks/new", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE site_id = 1 AND vlan = 100 AND sous_reseau = '10.60.0.0/22' AND passerelle = '10.60.0.1'`); n != 1 {
		t.Fatal("réseau non normalisé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_network_created' AND detail = 'Gestion · Clinique Nord'`); n != 1 {
		t.Error("journal de la création")
	}
	corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String()
	for _, m := range []string{"Gestion", "10.60.0.0/22", "/1022</span>", "10.60.2.1 – 10.60.2.200", `href="/sites/1/networks/1"`, `href="/sites/1/networks/new"`, `class="on" href="/sites/1/networks"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	// Saisies refusées : le formulaire revient en 400, rien n'est écrit.
	for cas, g := range map[string]url.Values{
		"nom":         {"nom": {" "}},
		"vlan":        {"nom": {"x"}, "vlan": {"5000"}},
		"vlan texte":  {"nom": {"x"}, "vlan": {"dix"}},
		"sous-réseau": {"nom": {"x"}, "sous_reseau": {"10.60.0.0"}},
		"passerelle":  {"nom": {"x"}, "sous_reseau": {"10.60.0.0/22"}, "passerelle": {"10.30.0.1"}},
		"dhcp seul":   {"nom": {"x"}, "dhcp_debut": {"10.60.0.5"}},
		"dhcp ordre":  {"nom": {"x"}, "dhcp_debut": {"10.60.0.9"}, "dhcp_fin": {"10.60.0.5"}},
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
	if !strings.Contains(corps, "Management") || strings.Contains(corps, "/networks/new") || !strings.Contains(corps, `href="/sites/1/networks/1"`) {
		t.Errorf("lecture seule :\n%s", corps)
	}
	for _, c := range []struct{ methode, chemin string }{{"GET", "/sites/1/networks/new"}, {"GET", "/sites/1/networks/1/edit"}, {"POST", "/sites/1/networks/1/reserve"},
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

// TestEquipements : fiche générique, ports reliés des deux côtés, panneau
// de brassage à deux faces ; réduire les ports ou retirer l'équipement
// débranche ; la fiche se lit sans le droit, sans s'écrire.
func TestEquipements(t *testing.T) {
	d, envoyer := hub(t)
	creer := func(f url.Values) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("création de %s : %d\n%s", f.Get("nom"), w.Code, w.Body)
		}
	}
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Gestion"}, "vlan": {"100"}, "sous_reseau": {"10.60.0.0/22"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	creer(url.Values{"nom": {"SW-01"}, "type": {"switch"}, "marque": {"Acme"}, "modele": {"S16 PoE"}, "numero_serie": {"SN-0001"},
		"adresse": {"10.60.1.53"}, "ports": {"18"}, "identifiant": {"7"}})
	creer(url.Values{"nom": {"Panneau A"}, "type": {"panneau"}, "ports": {"24"}})
	creer(url.Values{"nom": {"Caméra 110"}, "type": {"camera"}, "adresse": {"192.168.1.110"}, "ports": {"1"}})
	corps := envoyer("GET", "/sites/1/equipment", nil, "zoe").Body.String()
	for _, m := range []string{"SW-01", "Acme S16 PoE", "SN-0001", "10.60.1.53", `<span class="muted">Gestion</span>`, "0/18", "Panneau de brassage", "Clé Wi-Fi invités"} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	if strings.Contains(corps, "/equipment/new") {
		t.Error("création proposée sans le droit")
	}
	// Switch port 3 › avant du port 5 du panneau ; arrière du port 5 › caméra.
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"l_3": {"Cam 110"}, "r_3": {"1"}, "va_3": {"2:avant"}, "pa_3": {"5"}, "ta_4": {"Borne hall"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("ports du switch : %d\n%s", w.Code, w.Body)
	}
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"va_5": {"1:avant"}, "pa_5": {"3"}, "vb_5": {"3:avant"}, "pb_5": {"1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("ports du panneau : %d\n%s", w.Code, w.Body)
	}
	lien := func(eq, n int, face string) string {
		t.Helper()
		var v string
		if err := d.DB.QueryRow(`SELECT IFNULL(vers_equipement_id || ':' || vers_port || ':' || vers_face, vers_texte) FROM site_ports WHERE equipement_id = ? AND numero = ? AND face = ?`, eq, n, face).Scan(&v); err != nil {
			t.Fatalf("port %d:%d:%s : %v", eq, n, face, err)
		}
		return v
	}
	for _, c := range []struct {
		eq, n         int
		face, attendu string
	}{{1, 3, "avant", "2:5:avant"}, {2, 5, "avant", "1:3:avant"}, {2, 5, "arriere", "3:1:avant"}, {3, 1, "avant", "2:5:arriere"}, {1, 4, "avant", "Borne hall"}} {
		if v := lien(c.eq, c.n, c.face); v != c.attendu {
			t.Errorf("%d:%d:%s › %q, attendu %q", c.eq, c.n, c.face, v, c.attendu)
		}
	}
	corps = envoyer("GET", "/sites/1/equipment/2", nil, "zoe").Body.String()
	for _, m := range []string{`<fieldset class="champs c4 fs0" disabled>`, `name="na_5" value="SW-01"`, `name="va_5" value="1:avant"`, `name="nb_5" value="Caméra 110"`, `name="vb_5" value="3:avant"`, `name="pb_5" value="1"`, ">Arrière</th>"} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche du panneau sans %q", m)
		}
	}
	if strings.Contains(corps, `form="f-ports"`) {
		t.Error("enregistrement proposé sans le droit")
	}
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("ports sans le droit : %d", w.Code)
	}
	// Rebrancher le port 3 du switch ailleurs libère l'avant du panneau.
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"va_3": {"2:avant"}, "pa_3": {"6"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if v := lien(2, 5, "avant"); v != "" {
		t.Errorf("ancien port du panneau encore relié : %q", v)
	}
	if v := lien(2, 6, "avant"); v != "1:3:avant" {
		t.Errorf("nouveau port du panneau : %q", v)
	}
	// Liens refusés : port hors de l'équipement, face inconnue, équipement d'ailleurs.
	for cas, f := range map[string]url.Values{
		"port":       {"va_1": {"2:avant"}, "pa_1": {"25"}},
		"face":       {"va_1": {"3:arriere"}, "pa_1": {"1"}},
		"équipement": {"va_1": {"99:avant"}, "pa_1": {"1"}},
		"sans port":  {"va_1": {"2:avant"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/1/ports", f, "marc"); w.Code != http.StatusBadRequest {
			t.Errorf("lien refusé (%s) : %d", cas, w.Code)
		}
	}
	// Moins de ports sur le panneau : ses liens au-delà tombent des deux côtés.
	if w := envoyer("POST", "/sites/1/equipment/2", url.Values{"nom": {"Panneau A"}, "type": {"panneau"}, "ports": {"4"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if a, b := lien(1, 3, "avant"), lien(3, 1, "avant"); a != "" || b != "" {
		t.Errorf("liens vers des ports disparus : %q, %q", a, b)
	}
	// Retrait : débranché, plus listé, la ligne reste.
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"va_1": {"3:avant"}, "pa_1": {"1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/3/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if v := lien(1, 1, "avant"); v != "" {
		t.Errorf("port encore relié à un équipement retiré : %q", v)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE retire_le IS NOT NULL`); n != 1 {
		t.Error("ligne de l'équipement retiré")
	}
	// Saisies refusées.
	for cas, f := range map[string]url.Values{
		"type":        {"nom": {"x"}, "type": {"grille-pain"}},
		"ports":       {"nom": {"x"}, "type": {"switch"}, "ports": {"500"}},
		"adresse":     {"nom": {"x"}, "type": {"switch"}, "adresse": {"dix"}},
		"identifiant": {"nom": {"x"}, "type": {"switch"}, "identifiant": {"8"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", cas, w.Code)
		}
	}
	if w := envoyer("GET", "/sites/2/equipment", nil, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("site invisible : %d", w.Code)
	}
}

// TestAdresses : la page d'un réseau donne sa charge et chaque adresse
// (passerelle, équipement, réservée, DHCP, libre) ; une adresse se réserve
// et se libère avec le droit de documenter.
// TestPortsEtFibre : connecteur et profil par port ; un seul type de
// panneau, le support se choisit par port ; « panneau-fibre-duplex »
// (choix d'avant la 970) crée un panneau aux ports fibre duplex.
func TestPortsEtFibre(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "ports": {"4"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"c_1": {"rj45"}, "m_1": {"acces"}, "c_4": {"sfp"}, "m_4": {"trunk"}, "l_4": {"Montée"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("ports : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND ((numero = 1 AND connecteur = 'rj45' AND mode = 'acces') OR (numero = 4 AND connecteur = 'sfp' AND mode = 'trunk' AND libelle = 'Montée'))`); n != 2 {
		t.Errorf("%d ports typés", n)
	}
	corps := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	for _, m := range []string{`name="c_4"`, `<option value="sfp" selected>SFP</option>`, `<option value="trunk" selected>Trunk</option>`, `<option value="acces" selected>Accès</option>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"c_1": {"bnc"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("connecteur inconnu : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"PF-01"}, "type": {"panneau-fibre-duplex"}, "ports": {"12"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("panneau fibre : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE nom = 'PF-01' AND type = 'panneau' AND support = ''`); n != 1 {
		t.Error("panneau fibre rangé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND face = 'avant' AND support = 'fibre-duplex'`); n != 12 {
		t.Errorf("%d ports fibre duplex", n)
	}
	corps = envoyer("GET", "/sites/1/equipment/2", nil, "marc").Body.String()
	for _, m := range []string{`<option value="panneau" selected>Panneau de brassage</option>`, `name="s_1"`, `<option value="fibre-duplex" selected>Fibre duplex</option>`, `name="nb_1"`, ">Support</th>"} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche du panneau sans %q", m)
		}
	}
	if strings.Contains(corps, `name="c_1"`) || strings.Contains(corps, `name="ad_1"`) || strings.Contains(corps, "panneau-fibre") {
		t.Error("fiche du panneau : connecteur, adresse ou type fibre")
	}
	if c := envoyer("GET", "/sites/1/equipment", nil, "marc").Body.String(); !strings.Contains(c, "Panneau de brassage") || strings.Contains(c, "Panneau fibre") {
		t.Error("liste : genre du panneau")
	}
	// Supports mélangés, port par port ; un support inconnu est refusé.
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"s_1": {"rj45"}, "s_2": {"fibre-simplex"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND ((numero = 1 AND support = 'rj45') OR (numero = 2 AND support = 'fibre-simplex'))`); n != 2 {
		t.Error("supports par port")
	}
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"s_1": {"coax"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("support inconnu : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"x"}, "type": {"panneau-fibre-triplex"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("support inconnu : %d", w.Code)
	}
}

func TestAdresses(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Caméras"}, "vlan": {"108"}, "sous_reseau": {"192.168.8.0/24"},
		"passerelle": {"192.168.8.1"}, "dhcp_debut": {"192.168.8.100"}, "dhcp_fin": {"192.168.8.199"}}, "marc"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/networks/1" {
		t.Fatalf("création : %d %s", w.Code, w.Header().Get("Location"))
	}
	for _, f := range []url.Values{
		{"nom": {"Caméra 110"}, "type": {"camera"}, "adresse": {"192.168.8.10"}},
		{"nom": {"Caméra 150"}, "type": {"camera"}, "adresse": {"192.168.8.150"}},
		{"nom": {"Ailleurs"}, "type": {"serveur"}, "adresse": {"10.0.0.5"}, "ports": {"0"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	if w := envoyer("POST", "/sites/1/networks/1/reserve", url.Values{"adresse": {"192.168.8.20"}, "libelle": {"Imprimante accueil"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("réservation : %d\n%s", w.Code, w.Body)
	}
	for cas, f := range map[string]url.Values{
		"déjà réservée":     {"adresse": {"192.168.8.20"}},
		"hors réseau":       {"adresse": {"192.168.9.20"}},
		"illisible":         {"adresse": {"vingt"}},
		"réseau":            {"adresse": {"192.168.8.0"}},
		"diffusion":         {"adresse": {"192.168.8.255"}},
		"série trop longue": {"adresse": {"192.168.8.250"}, "nombre": {"10"}},
		"nombre nul":        {"adresse": {"192.168.8.30"}, "nombre": {"0"}},
		"nombre illisible":  {"adresse": {"192.168.8.30"}, "nombre": {"dix"}},
	} {
		if w := envoyer("POST", "/sites/1/networks/1/reserve", f, "marc"); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", cas, w.Code)
		}
	}
	// 254 adresses : passerelle, 2 équipements, 1 réservation ; la plage
	// DHCP de 100 en a une de prise.
	corps := envoyer("GET", "/sites/1/networks/1", nil, "zoe").Body.String()
	for _, m := range []string{"4 prises", "99 en DHCP", "151 libres", "2 %", `class="c passerelle" title="192.168.8.1"`,
		`class="c equipement" href="/sites/1/equipment/1" title="192.168.8.10 · Caméra 110"`, `class="c reservee" title="192.168.8.20 · Imprimante accueil"`,
		`class="c dhcp" title="192.168.8.100"`, `class="c libre" title="192.168.8.254"`, "Imprimante accueil"} {
		if !strings.Contains(corps, m) {
			t.Errorf("page du réseau sans %q", m)
		}
	}
	for _, m := range []string{"/reserve", "/release", "/edit", "Ailleurs", `title="192.168.8.0"`, `title="192.168.8.255"`} {
		if strings.Contains(corps, m) {
			t.Errorf("page du réseau en lecture avec %q", m)
		}
	}
	corps = envoyer("GET", "/sites/1/networks/1?a=192.168.8.30", nil, "marc").Body.String()
	for _, m := range []string{`href="/sites/1/networks/1?b=1&amp;a=192.168.8.30#reserver"`, `name="adresse" value="192.168.8.30"`, "/reservations/1/release", "/sites/1/networks/1/edit"} {
		if !strings.Contains(corps, m) {
			t.Errorf("page du réseau en écriture sans %q", m)
		}
	}
	if corps := envoyer("GET", "/sites/1/networks", nil, "zoe").Body.String(); !strings.Contains(corps, "4/254</span>") {
		t.Error("charge absente de la liste")
	}
	if w := envoyer("POST", "/sites/1/networks/1/reservations/1/release", url.Values{}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("libération sans le droit : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/networks/1/reservations/1/release", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("libération : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_reservations WHERE retire_le IS NOT NULL`); n != 1 {
		t.Error("la réservation libérée garde sa ligne")
	}
	if w := envoyer("POST", "/sites/1/networks/1/reserve", url.Values{"adresse": {"192.168.8.20"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Errorf("réserver de nouveau une adresse libérée : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action IN ('journal.site_address_reserved', 'journal.site_address_released') AND detail LIKE '192.168.8.%'`); n != 3 {
		t.Errorf("journal : %d", n)
	}
	// Un /22 : un /24 à la fois, avec ses voisins.
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Gestion"}, "sous_reseau": {"10.60.0.0/22"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	corps = envoyer("GET", "/sites/1/networks/2", nil, "marc").Body.String()
	if !strings.Contains(corps, `title="10.60.0.1"`) || strings.Contains(corps, `title="10.60.1.1"`) || !strings.Contains(corps, ">1/4<") || !strings.Contains(corps, `href="/sites/1/networks/2?b=2&amp;vue=adresses"`) {
		t.Error("premier /24 d'un /22")
	}
	corps = envoyer("GET", "/sites/1/networks/2?b=4", nil, "marc").Body.String()
	if !strings.Contains(corps, `title="10.60.3.254"`) || strings.Contains(corps, `title="10.60.0.1"`) || strings.Contains(corps, "?b=5") || !strings.Contains(corps, `name="b" value="4"`) {
		t.Error("dernier /24 d'un /22")
	}
	if corps := envoyer("GET", "/sites/1/networks/2?a=10.60.2.7", nil, "marc").Body.String(); !strings.Contains(corps, ">3/4<") {
		t.Error("le /24 de l'adresse à réserver")
	}
	if w := envoyer("POST", "/sites/1/networks/2/reserve", url.Values{"adresse": {"10.60.2.7"}, "b": {"3"}}, "marc"); w.Header().Get("Location") != "/sites/1/networks/2?b=3" {
		t.Errorf("retour après réservation : %s", w.Header().Get("Location"))
	}
	// Série : 15 adresses d'un coup sous le même libellé ; celle déjà
	// réservée est passée.
	if w := envoyer("POST", "/sites/1/networks/2/reserve", url.Values{"adresse": {"10.60.2.5"}, "libelle": {"Caméras étage 2"}, "nombre": {"15"}, "b": {"3"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("série : %d", w.Code)
	}
	var faites, etiquetees int
	if err := d.DB.QueryRow(`SELECT COUNT(*), SUM(libelle = 'Caméras étage 2') FROM site_reservations WHERE reseau_id = 2 AND retire_le IS NULL AND adresse LIKE '10.60.2.%'`).Scan(&faites, &etiquetees); err != nil {
		t.Fatal(err)
	}
	if faites != 15 || etiquetees != 14 {
		t.Errorf("série : %d réservations, %d sous le libellé", faites, etiquetees)
	}
	if corps := envoyer("GET", "/sites/1/networks/2?b=3", nil, "marc").Body.String(); !strings.Contains(corps, `title="10.60.2.19 · Caméras étage 2"`) || strings.Contains(corps, `class="c reservee" title="10.60.2.20`) || !strings.Contains(corps, `name="nombre" value="1"`) {
		t.Error("plan après une série")
	}
	// Un /16 : charge calculée, pas de plan.
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Grand"}, "sous_reseau": {"172.16.0.0/16"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if corps := envoyer("GET", "/sites/1/networks/3", nil, "marc").Body.String(); strings.Contains(corps, `class="cases"`) || !strings.Contains(corps, "65534 libres") {
		t.Error("grand réseau : plan dessiné ou charge absente")
	}
}

// TestReleve : le dernier scan d'un boîtier du site sur le sous-réseau
// marque les adresses vues ; une adresse vue et non documentée mène à une
// fiche préremplie. Le relevé se lance par un boîtier en ligne, avec le
// droit des outils.
func TestReleve(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Caméras"}, "sous_reseau": {"192.168.8.0/24"}, "passerelle": {"192.168.8.1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"Caméra 110"}, "type": {"camera"}, "adresse": {"192.168.8.10"}, "mac": {"AC-CC-8E-11-22-33"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("équipement : %d\n%s", w.Code, w.Body)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"Caméra 111"}, "type": {"camera"}, "adresse": {"192.168.8.11"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"x"}, "type": {"camera"}, "mac": {"pas une mac"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("MAC illisible : %d", w.Code)
	}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1), (2, 'Relais-02', 2)`); err != nil {
		t.Fatal(err)
	}
	// Sans relevé : rien de vu ; bouton éteint tant qu'aucun boîtier n'est en ligne.
	corps := envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String()
	if strings.Contains(corps, "non documentée") || !strings.Contains(corps, `disabled title="Aucun boîtier du site en ligne"`) {
		t.Error("page sans relevé")
	}
	d.Agents.(*apptest.FauxAgents).Connectes = map[int64]bool{1: true, 2: true}
	corps = envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String()
	for _, m := range []string{`action="/devices/1/tools/scan"`, `name="cible" value="192.168.8.0/24"`, `name="profil" value="decouverte"`, "Relever par Relais-01"} {
		if !strings.Contains(corps, m) {
			t.Errorf("lancement sans %q", m)
		}
	}
	if strings.Contains(corps, "/devices/2/") {
		t.Error("boîtier d'un autre site proposé")
	}
	if strings.Contains(envoyer("GET", "/sites/1/networks/1", nil, "zoe").Body.String(), "/tools/scan") {
		t.Error("relevé proposé sans le droit des outils")
	}
	poser := func(id string, boitier, fini int, cible string, hotes ...agentproto.HoteScan) {
		t.Helper()
		brut, _ := json.Marshal(agentproto.ResultatOutil{Hotes: hotes})
		scelle, err := d.Cles.Sceller(brut)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le, resultat) VALUES (?, ?, 'scan', ?, ?, ?, ?)`,
			id, boitier, `{"profil":"decouverte","cible":"`+cible+`"}`, fini-5, fini, scelle); err != nil {
			t.Fatal(err)
		}
	}
	poser("o-vieux", 1, 1000, "192.168.8.0/24", agentproto.HoteScan{IP: "192.168.8.99"})
	poser("o-autre", 2, 3000, "192.168.8.0/24", agentproto.HoteScan{IP: "192.168.8.98"})
	poser("o-ailleurs", 1, 3000, "192.168.9.0/24", agentproto.HoteScan{IP: "192.168.8.97"})
	poser("o-neuf", 1, 2000, "192.168.8.0/24",
		agentproto.HoteScan{IP: "192.168.8.1"}, agentproto.HoteScan{IP: "192.168.8.10", MAC: "AC:CC:8E:11:22:33", Fabricant: "Axis"},
		agentproto.HoteScan{IP: "192.168.8.50", MAC: "00:11:22:33:44:55", Fabricant: "Hangzhou Hikvision Digital Technology", Nom: "nvr-hall"}, agentproto.HoteScan{IP: "192.168.8.51"})
	// Onglet du relevé : les adresses vues, non documentées.
	corps = envoyer("GET", "/sites/1/networks/1?vue=releve", nil, "marc").Body.String()
	for _, m := range []string{"3 prises", "2 vues, non documentées", "249 libres", "Relais-01", `href="/devices/1/tools/runs/o-neuf"`,
		`class="c vue" href="/sites/1/networks/1?b=1&amp;vue=releve" title="192.168.8.50 · nvr-hall · Hangzhou Hikvision Digital Technology"`, `name="a" value="192.168.8.50"`, `name="seule" value="192.168.8.51"`,
		"00:11:22:33:44:55", `href="/sites/1/networks/1?a=192.168.8.51#reserver"`, `action="/sites/1/networks/1/survey/create"`, "Créer les fiches cochées", `src="/static/js/cocher.js"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page avec relevé sans %q", m)
		}
	}
	for _, m := range []string{"192.168.8.99", "192.168.8.98", "192.168.8.97", "Caméra 110"} {
		if strings.Contains(corps, `<td class="mono">`+m) || strings.Contains(corps, ">"+m+"</a>") {
			t.Errorf("liste du relevé avec %s", m)
		}
	}
	// L'autre liste : les adresses documentées, vues ou absentes du relevé.
	corps = envoyer("GET", "/sites/1/networks/1?vue=adresses", nil, "marc").Body.String()
	for _, m := range []string{`<span class="mono">AC:CC:8E:11:22:33</span>`, `<span class="muted">absente</span>`, ">Caméra 110</a>", `href="/sites/1/networks/1?b=1&amp;vue=adresses" aria-current="page"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("adresses documentées sans %q", m)
		}
	}
	if strings.Contains(corps, `name="a" value=`) {
		t.Error("adresses documentées : liste du relevé affichée")
	}
	if corps := envoyer("GET", "/sites/1/networks/1", nil, "zoe").Body.String(); strings.Contains(corps, "survey/create") || strings.Contains(corps, `name="a"`) || !strings.Contains(corps, "nvr-hall") {
		t.Error("relevé en lecture seule")
	}
	if corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String(); !strings.Contains(corps, "5/254</span>") {
		t.Error("la liste ne compte pas les adresses vues")
	}
	// Oublier : l'adresse quitte le relevé, jusqu'à ce qu'un relevé plus
	// récent la revoie.
	if w := envoyer("POST", "/sites/1/networks/1/survey/forget", url.Values{"oublier": {"192.168.8.51"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("oubli sans le droit : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/networks/1/survey/forget", url.Values{"oublier": {"192.168.8.51"}}, "marc"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/networks/1?vue=releve" {
		t.Fatalf("oubli : %d %s", w.Code, w.Header().Get("Location"))
	}
	corps = envoyer("GET", "/sites/1/networks/1?vue=releve", nil, "marc").Body.String()
	if strings.Contains(corps, `value="192.168.8.51"`) || !strings.Contains(corps, `name="oublier" value="192.168.8.50" formaction="/sites/1/networks/1/survey/forget"`) || !strings.Contains(corps, "1 vue, non documentée") {
		t.Error("adresse oubliée encore au relevé, ou bouton absent")
	}
	if _, err := d.DB.Exec(`UPDATE site_adresses_oubliees SET oublie_le = 1500`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(envoyer("GET", "/sites/1/networks/1?vue=releve", nil, "marc").Body.String(), `name="seule" value="192.168.8.51"`) {
		t.Error("adresse revue par un relevé plus récent : toujours oubliée")
	}
	if _, err := d.DB.Exec(`DELETE FROM site_adresses_oubliees`); err != nil {
		t.Fatal(err)
	}
	// Création directe : les adresses cochées deviennent des fiches ; une
	// adresse hors relevé ou déjà documentée est ignorée.
	if w := envoyer("POST", "/sites/1/networks/1/survey/create", url.Values{"a": {"192.168.8.50"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("création sans le droit : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/networks/1/survey/create", url.Values{"a": {"192.168.8.50", "192.168.8.10", "192.168.8.99", "10.0.0.1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE nom = 'nvr-hall' AND type = 'camera' AND adresse = '192.168.8.50' AND mac = '00:11:22:33:44:55' AND marque = 'Hikvision'`); n != 1 {
		t.Error("fiche créée depuis le relevé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements`); n != 3 {
		t.Errorf("%d équipements après la création", n)
	}
	if corps := envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String(); !strings.Contains(corps, "1 vue, non documentée") || !strings.Contains(corps, "4 prises") {
		t.Error("après création de la fiche")
	}
	// Le bouton d'une ligne ne crée que la sienne, cases cochées ou non ;
	// sans nom lu, la fiche prend l'adresse pour nom.
	if w := envoyer("POST", "/sites/1/networks/1/survey/create", url.Values{"seule": {"192.168.8.51"}, "a": {"192.168.8.99"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE nom = '192.168.8.51' AND type = 'autre' AND adresse = '192.168.8.51' AND mac = ''`); n != 1 {
		t.Error("fiche créée par le bouton de la ligne")
	}
	// Sans onglet demandé : les adresses documentées, onglet placé en premier.
	if corps := envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String(); !strings.Contains(corps, `vue=adresses" aria-current="page"`) || strings.Index(corps, "vue=adresses\"") > strings.Index(corps, "vue=releve\">") {
		t.Error("onglet par défaut")
	}
	// La passerelle vue reste proposée tant qu'elle n'a pas de fiche ; sa
	// fiche est un routeur.
	if corps := envoyer("GET", "/sites/1/networks/1?vue=releve", nil, "marc").Body.String(); !strings.Contains(corps, `name="a" value="192.168.8.1"`) {
		t.Error("passerelle vue absente du relevé")
	}
	if w := envoyer("POST", "/sites/1/networks/1/survey/create", url.Values{"seule": {"192.168.8.1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE type = 'routeur' AND adresse = '192.168.8.1'`); n != 1 {
		t.Error("fiche de la passerelle")
	}
	if corps := envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String(); !strings.Contains(corps, "Toutes les adresses relevées sont documentées") && !strings.Contains(corps, `href="/sites/1/networks/1?b=1&amp;vue=adresses" aria-current="page"`) {
		t.Error("relevé entièrement documenté")
	}
	// Un autre réseau du même routeur : l'adresse vue avec la MAC d'une
	// fiche est documentée par elle ; le boîtier, listé sans MAC, est
	// reconnu.
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Bureaux"}, "sous_reseau": {"192.168.9.0/24"}, "passerelle": {"192.168.9.1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	poser("o-bureaux", 1, 3500, "192.168.9.0/24", agentproto.HoteScan{IP: "192.168.9.1", MAC: "ac:cc:8e:11:22:33"}, agentproto.HoteScan{IP: "192.168.9.3"}, agentproto.HoteScan{IP: "192.168.9.7", MAC: "AC-CC-8E-11-22-33"}, agentproto.HoteScan{IP: "192.168.9.8", MAC: "00:00:5E:00:53:01"})
	corps = envoyer("GET", "/sites/1/networks/2?vue=releve", nil, "marc").Body.String()
	if strings.Contains(corps, `name="a" value="192.168.9.1"`) || strings.Contains(corps, `name="a" value="192.168.9.7"`) || strings.Contains(corps, `name="a" value="192.168.9.3"`) || !strings.Contains(corps, `name="a" value="192.168.9.8"`) || !strings.Contains(corps, "1 vue, non documentée") {
		t.Error("relevé d'un autre réseau : même MAC et boîtier")
	}
	corps = envoyer("GET", "/sites/1/networks/2", nil, "marc").Body.String()
	for _, m := range []string{`<td class="mono">192.168.9.7</td><td>Équipement</td>`, `>Caméra 110</a>`, `<td class="mono">192.168.9.3</td><td>Boîtier</td>`, "Relais-01", `class="c boitier" title="192.168.9.3 · Relais-01"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("adresses documentées sans %q", m)
		}
	}
	// Analyse des ports : ports ouverts dans la liste et sur la fiche ; un
	// flux RTSP fait une caméra.
	brut, _ := json.Marshal(agentproto.ResultatOutil{Hotes: []agentproto.HoteScan{{IP: "192.168.9.8", MAC: "00:00:5E:00:53:01", Ports: []int{80, 554}, Nom: "cam-0001", Description: "ACME M100 - 00005E005301"}, {IP: "192.168.9.7", Ports: []int{22, 443}}}})
	scelle, err := d.Cles.Sceller(brut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le, resultat) VALUES ('o-ports', 1, 'scan', '{"profil":"ports-courants","cible":"192.168.9.0/24"}', 3600, 3700, ?)`, scelle); err != nil {
		t.Fatal(err)
	}
	corps = envoyer("GET", "/sites/1/networks/2?vue=releve", nil, "marc").Body.String()
	for _, m := range []string{"Ports ouverts", `<td class="mono">80, 554</td>`, `cam-0001 <span class="muted">ACME M100 - 00005E005301</span>`, `name="profil" value="ports-courants"`, "Analyser les ports par Relais-01"} {
		if !strings.Contains(corps, m) {
			t.Errorf("relevé avec ports sans %q", m)
		}
	}
	if w := envoyer("POST", "/sites/1/networks/2/survey/create", url.Values{"seule": {"192.168.9.8"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	var id int64
	if err := d.DB.QueryRow(`SELECT id FROM site_equipements WHERE adresse = '192.168.9.8' AND type = 'camera' AND nom = 'cam-0001' AND modele = 'ACME M100'`).Scan(&id); err != nil {
		t.Fatalf("fiche déduite des ports : %v", err)
	}
	corps = envoyer("GET", "/sites/1/equipment/"+strconv.FormatInt(id, 10), nil, "marc").Body.String()
	if !strings.Contains(corps, `<span class="badge mono">2</span></summary><ul class="ouverts"><li><span class="mono">80</span> <span class="muted">HTTP</span></li><li><span class="mono">554</span> <span class="muted">RTSP</span></li></ul></details>`) || !strings.Contains(corps, "/tools/runs/o-ports") {
		t.Error("fiche sans les ports ouverts")
	}
	// Scan en cours : le bouton laisse la place au suivi.
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le) VALUES ('o-cours', 1, 'scan', '{"profil":"decouverte","cible":"192.168.8.0/24"}', 4000)`); err != nil {
		t.Fatal(err)
	}
	corps = envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String()
	if !strings.Contains(corps, `href="/devices/1/tools/runs/o-cours">Relevé en cours`) || strings.Contains(corps, "/tools/scan") {
		t.Error("scan en cours")
	}
}

// TestBaies : création à l'unité et en série, placement des équipements
// (dans la baie, sans chevauchement), charge en unités, photos chiffrées
// sur disque, retrait.
// TestBaieAjouterDeplacer : depuis la vue d'une baie, un panneau ou une
// multiprise se crée et se place d'un geste ; un élément change d'unité
// sans changer de hauteur ; caméras et bornes ne sont pas proposées au
// placement.
func TestBaieAjouterDeplacer(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"IDF-10"}, "hauteur": {"20"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	for _, f := range []url.Values{
		{"nom": {"Caméra hall"}, "type": {"camera"}, "adresse": {"10.60.0.9"}},
		{"nom": {"Cœur"}, "type": {"switch"}, "adresse": {"10.60.0.2"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	ajouter := func(f url.Values, code int) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/racks/1/add", f, "marc"); w.Code != code {
			t.Errorf("ajout %v : %d", f, w.Code)
		}
	}
	ajouter(url.Values{"nom": {"PP-A"}, "type": {"panneau"}, "u": {"20"}, "a": {""}}, http.StatusSeeOther)
	ajouter(url.Values{"nom": {"PDU 1"}, "type": {"multiprise"}, "u": {"1"}, "a": {"2"}}, http.StatusSeeOther)
	ajouter(url.Values{"nom": {"PP-B"}, "type": {"panneau"}, "u": {"2"}, "a": {""}}, http.StatusBadRequest) // place prise
	ajouter(url.Values{"nom": {"Cam"}, "type": {"camera"}, "u": {"5"}, "a": {""}}, http.StatusBadRequest)   // pas un type de baie
	ajouter(url.Values{"nom": {""}, "type": {"panneau"}, "u": {"5"}, "a": {""}}, http.StatusBadRequest)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements`); n != 4 {
		t.Fatalf("%d équipements : un refus a créé une fiche", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE nom = 'PDU 1' AND type = 'autre' AND variante = 'multiprise' AND baie_id = 1 AND position_u = 1 AND hauteur_u = 2`); n != 1 {
		t.Error("multiprise mal créée")
	}
	if w := envoyer("POST", "/sites/1/racks/1/reserve", url.Values{"libelle": {"Tiers"}, "u": {"10"}, "a": {"11"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	deplacer := func(quoi, id, u string, code int) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/racks/1/move", url.Values{"quoi": {quoi}, "id": {id}, "u": {u}}, "marc"); w.Code != code {
			t.Errorf("déplacement %s%s vers U%s : %d", quoi, id, u, w.Code)
		}
	}
	deplacer("e", "4", "2", http.StatusSeeOther)    // la multiprise monte d'une unité, sur elle-même
	deplacer("e", "4", "10", http.StatusBadRequest) // sur l'espace réservé
	deplacer("e", "4", "20", http.StatusBadRequest) // dépasse le haut
	deplacer("e", "2", "5", http.StatusNotFound)    // pas dans la baie
	deplacer("r", "1", "11", http.StatusSeeOther)
	deplacer("r", "1", "19", http.StatusBadRequest) // sur le panneau
	deplacer("r", "9", "5", http.StatusNotFound)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 4 AND position_u = 2 AND hauteur_u = 2`); n != 1 {
		t.Error("multiprise non déplacée")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_baie_reserves WHERE id = 1 AND position_u = 11 AND hauteur_u = 2`); n != 1 {
		t.Error("réserve non déplacée")
	}
	corps := envoyer("GET", "/sites/1/racks/1", nil, "marc").Body.String()
	for _, m := range []string{`action="/sites/1/racks/1/move"`, `action="/sites/1/racks/1/put"`, `href="/sites/1/racks/1?add=1" data-ajout`, `src="/static/js/baie.js"`, "Multiprise",
		`class="eq autre multiprise" draggable="true" data-quoi="e" data-id="4" data-u="2" data-h="2"`, `data-quoi="r" data-id="1" data-u="11"`,
		`<option value="Cœur · 10.60.0.2">`, `name="mode" value="place" checked`} {
		if !strings.Contains(corps, m) {
			t.Errorf("vue sans %q", m)
		}
	}
	if strings.Contains(corps, `<option value="Caméra hall`) {
		t.Error("caméra proposée au placement")
	}
	lecture := envoyer("GET", "/sites/1/racks/1", nil, "zoe").Body.String()
	for _, m := range []string{"draggable", "baie.js", "/move", "/put", "baie-dlg", "add=1"} {
		if strings.Contains(lecture, m) {
			t.Errorf("lecture seule avec %q", m)
		}
	}
	if w := envoyer("POST", "/sites/1/racks/1/move", url.Values{"quoi": {"e"}, "id": {"4"}, "u": {"5"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("déplacement sans le droit : %d", w.Code)
	}
	// Fenêtre d'ajout : un seul formulaire, trois modes. L'équipement se
	// désigne par son label (nom · adresse), sans égard à la casse.
	mettre := func(f url.Values, code int) string {
		t.Helper()
		w := envoyer("POST", "/sites/1/racks/1/put", f, "marc")
		if w.Code != code {
			t.Errorf("fenêtre %v : %d", f, w.Code)
		}
		return w.Body.String()
	}
	mettre(url.Values{"mode": {"place"}, "choix": {"cœur · 10.60.0.2"}, "u": {"15"}, "a": {""}}, http.StatusSeeOther)
	mettre(url.Values{"mode": {"add"}, "nom": {"PP-C"}, "type": {"panneau"}, "u": {"16"}, "a": {""}}, http.StatusSeeOther)
	mettre(url.Values{"mode": {"reserve"}, "libelle": {"Opérateur"}, "u": {"17"}, "a": {"18"}}, http.StatusSeeOther)
	refus := mettre(url.Values{"mode": {"place"}, "choix": {"Caméra hall · 10.60.0.9"}, "u": {"8"}, "a": {""}}, http.StatusBadRequest)
	for _, m := range []string{`id="ajout" open>`, `name="choix" value="Caméra hall · 10.60.0.9"`, `name="u" value="8"`, `name="mode" value="place" checked`} {
		if !strings.Contains(refus, m) {
			t.Errorf("refus sans %q", m)
		}
	}
	refus = mettre(url.Values{"mode": {"reserve"}, "libelle": {""}, "u": {"8"}, "a": {""}}, http.StatusBadRequest)
	if !strings.Contains(refus, `name="mode" value="reserve" checked`) {
		t.Error("refus : mode non repris")
	}
	if n := compter(t, d, `SELECT (SELECT COUNT(*) FROM site_equipements WHERE baie_id = 1 AND position_u IN (15, 16)) + (SELECT COUNT(*) FROM site_baie_reserves WHERE position_u = 17 AND hauteur_u = 2)`); n != 3 {
		t.Errorf("fenêtre d'ajout : %d éléments posés", n)
	}
	// Emplacement et note s'enregistrent depuis la vue, sans toucher au
	// nom ni à la hauteur ; en lecture, la note s'affiche sans formulaire.
	if w := envoyer("POST", "/sites/1/racks/1/note", url.Values{"emplacement": {"Local 2B"}, "note": {"Clé à l'accueil\nClim en panne"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Errorf("note : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_baies WHERE id = 1 AND nom = 'IDF-10' AND hauteur = 20 AND emplacement = 'Local 2B' AND note LIKE 'Clé à l''accueil%Clim en panne'`); n != 1 {
		t.Error("note non enregistrée")
	}
	if c := envoyer("GET", "/sites/1/racks/1", nil, "zoe").Body.String(); !strings.Contains(c, `<p class="baie-note-lue">Clé à l&#39;accueil`) || strings.Contains(c, "/note") {
		t.Error("note en lecture seule")
	}
	if w := envoyer("POST", "/sites/1/racks/1/note", url.Values{"note": {"x"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("note sans le droit : %d", w.Code)
	}
	// Fiche : la baie s'affiche dans le panneau de droite.
	f2 := envoyer("GET", "/sites/1/equipment/2", nil, "marc").Body.String()
	for _, m := range []string{`<aside class="cote posee">`, `<a href="/sites/1/racks/1">IDF-10</a> <span class="mono muted">U15</span>`,
		`<div class="mini">`, `<span class="b moi" style="grid-row:3 / span 1">Cœur</span>`, `href="/sites/1/equipment/5">PP-C</a>`} {
		if !strings.Contains(f2, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	// La multiprise garde sa variante quand sa fiche est enregistrée.
	fiche := envoyer("GET", "/sites/1/equipment/4", nil, "marc").Body.String()
	if !strings.Contains(fiche, `<option value="multiprise" selected>`) {
		t.Error("fiche : type multiprise non repris")
	}
}

func TestBaies(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/racks/batch", url.Values{"nombre": {"32"}, "hauteur": {"24"}, "prefixe": {"IDF-"}, "premier": {"1"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("série : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_baies WHERE site_id = 1 AND hauteur = 24`); n != 32 {
		t.Fatalf("%d baies", n)
	}
	corps := envoyer("GET", "/sites/1/racks", nil, "zoe").Body.String()
	for _, m := range []string{"IDF-01", "IDF-32", "0/24U", `class="on" href="/sites/1/racks"`, `<span class="badge">32</span>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	if strings.Contains(corps, "/racks/new") || strings.Contains(corps, "/racks/batch") {
		t.Error("création proposée sans le droit")
	}
	// Refus : nom déjà pris (à l'unité et en série, rien de créé), saisies hors bornes.
	for cas, c := range map[string]struct {
		chemin string
		f      url.Values
	}{
		"nom pris":        {"/sites/1/racks/new", url.Values{"nom": {"idf-05"}, "hauteur": {"12"}}},
		"série en double": {"/sites/1/racks/batch", url.Values{"nombre": {"3"}, "hauteur": {"12"}, "prefixe": {"IDF-"}, "premier": {"31"}}},
		"trop de baies":   {"/sites/1/racks/batch", url.Values{"nombre": {"101"}, "hauteur": {"12"}, "prefixe": {"X"}, "premier": {"1"}}},
		"hauteur":         {"/sites/1/racks/new", url.Values{"nom": {"MDF"}, "hauteur": {"61"}}},
		"sans nom":        {"/sites/1/racks/new", url.Values{"hauteur": {"12"}}},
	} {
		if w := envoyer("POST", c.chemin, c.f, "marc"); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", cas, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_baies`); n != 32 {
		t.Errorf("%d baies après les refus", n)
	}
	if w := envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"MDF"}, "hauteur": {"42"}, "emplacement": {"Sous-sol"}}, "marc"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/racks/33" {
		t.Fatalf("baie : %d %s", w.Code, w.Header().Get("Location"))
	}
	for _, f := range []url.Values{
		{"nom": {"Cœur"}, "type": {"switch"}, "ports": {"48"}, "adresse": {"10.60.0.2"}},
		{"nom": {"Onduleur"}, "type": {"onduleur"}},
		{"nom": {"Panneau A"}, "type": {"panneau"}, "ports": {"24"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	placer := func(f url.Values, code int) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/racks/33/place", f, "marc"); w.Code != code {
			t.Errorf("placement %v : %d", f, w.Code)
		}
	}
	placer(url.Values{"equipement": {"1"}, "u": {"40"}}, http.StatusSeeOther)
	placer(url.Values{"equipement": {"2"}, "u": {"1"}, "hauteur": {"4"}}, http.StatusSeeOther)
	placer(url.Values{"equipement": {"3"}, "u": {"4"}}, http.StatusBadRequest)                    // sur l'onduleur
	placer(url.Values{"equipement": {"3"}, "u": {"42"}, "hauteur": {"2"}}, http.StatusBadRequest) // dépasse
	placer(url.Values{"equipement": {"3"}, "u": {"0"}}, http.StatusBadRequest)
	placer(url.Values{"equipement": {"99"}, "u": {"10"}}, http.StatusBadRequest)
	placer(url.Values{"equipement": {"3"}, "u": {"39"}}, http.StatusSeeOther)
	// Déplacer un équipement sur sa propre place décalée ne se gêne pas lui-même.
	placer(url.Values{"equipement": {"2"}, "u": {"2"}, "hauteur": {"4"}}, http.StatusSeeOther)
	corps = envoyer("GET", "/sites/1/racks/33", nil, "zoe").Body.String()
	for _, m := range []string{"6/42U · 14 %", `style="grid-row:3 / span 1"><a href="/sites/1/equipment/1">Cœur</a>`, `class="eq onduleur" style="grid-row:38 / span 4"`,
		`class="eq panneau" style="grid-row:4 / span 1"`, "Sous-sol", `<span class="vide" style="grid-row:1">`} {
		if !strings.Contains(corps, m) {
			t.Errorf("vue de face sans %q", m)
		}
	}
	for _, m := range []string{"/place", "/unplace", "/photos\"", "/edit"} {
		if strings.Contains(corps, m) {
			t.Errorf("vue de face en lecture avec %q", m)
		}
	}
	if corps := envoyer("GET", "/sites/1/racks/33?u=12", nil, "marc").Body.String(); !strings.Contains(corps, `name="u" value="12"`) || !strings.Contains(corps, `href="/sites/1/racks/33?u=41" data-u="41"`) || !strings.Contains(corps, `id="ajout" open>`) {
		t.Error("placement prérempli")
	}
	if corps := envoyer("GET", "/sites/1/equipment", nil, "marc").Body.String(); !strings.Contains(corps, `<a href="/sites/1/racks/33">MDF</a> <span class="mono muted">U40</span>`) {
		t.Error("baie absente de la liste des équipements")
	}
	// Une baie ne se réduit pas sous son équipement le plus haut.
	if w := envoyer("POST", "/sites/1/racks/33", url.Values{"nom": {"MDF"}, "hauteur": {"39"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("réduction : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/racks/33/unplace/3", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Errorf("sortie : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/racks/33/unplace/3", url.Values{}, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("sortie d'un équipement hors baie : %d", w.Code)
	}
	// Espaces réservés : sur une place libre seulement, comptés dans la
	// charge, fermés au placement, puis libérés.
	reserver := func(f url.Values, code int) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/racks/33/reserve", f, "marc"); w.Code != code {
			t.Errorf("réservation %v : %d", f, w.Code)
		}
	}
	reserver(url.Values{"libelle": {"Opérateur"}, "u": {"20"}, "hauteur": {"4"}}, http.StatusSeeOther)
	reserver(url.Values{"libelle": {"Tiers"}, "u": {"40"}}, http.StatusBadRequest)                   // sur le Cœur
	reserver(url.Values{"libelle": {"Tiers"}, "u": {"23"}, "hauteur": {"2"}}, http.StatusBadRequest) // sur la réserve
	reserver(url.Values{"libelle": {"Tiers"}, "u": {"42"}, "hauteur": {"2"}}, http.StatusBadRequest) // dépasse
	reserver(url.Values{"libelle": {" "}, "u": {"30"}}, http.StatusBadRequest)
	placer(url.Values{"equipement": {"3"}, "u": {"21"}}, http.StatusBadRequest)
	if w := envoyer("POST", "/sites/1/racks/33/reserve", url.Values{"libelle": {"Tiers"}, "u": {"30"}}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("réservation sans le droit : %d", w.Code)
	}
	corps = envoyer("GET", "/sites/1/racks/33", nil, "marc").Body.String()
	for _, m := range []string{"9/42U", `class="eq reserve" draggable="true" data-quoi="r" data-id="1" data-u="20" data-h="4" style="grid-row:20 / span 4"><b>Opérateur</b>`, `action="/sites/1/racks/33/reserve/1/retire"`, `action="/sites/1/racks/33/put"`, `id="ajout"><form`} {
		if !strings.Contains(corps, m) {
			t.Errorf("vue de face sans %q", m)
		}
	}
	if strings.Contains(corps, `href="/sites/1/racks/33?u=21#placer"`) {
		t.Error("unité réservée offerte au placement")
	}
	if corps := envoyer("GET", "/sites/1/racks/33", nil, "zoe").Body.String(); !strings.Contains(corps, "Opérateur") || strings.Contains(corps, "/reserve") {
		t.Error("vue de face en lecture : réserve absente ou modifiable")
	}
	// Saisie « de U à U », dans un sens ou dans l'autre ; « à » vide : une unité.
	reserver(url.Values{"libelle": {"Tiers"}, "u": {"32"}, "a": {"30"}}, http.StatusSeeOther)
	reserver(url.Values{"libelle": {"Tiers 2"}, "u": {"34"}, "a": {""}}, http.StatusSeeOther)
	reserver(url.Values{"libelle": {"Tiers 3"}, "u": {"10"}, "a": {"x"}}, http.StatusBadRequest)
	placer(url.Values{"equipement": {"3"}, "u": {"36"}, "a": {"37"}}, http.StatusSeeOther)
	var bas, haut int
	d.DB.QueryRow(`SELECT position_u, hauteur_u FROM site_baie_reserves WHERE libelle = 'Tiers'`).Scan(&bas, &haut)
	if bas != 30 || haut != 3 {
		t.Errorf("réserve de U32 à U30 : U%d sur %d", bas, haut)
	}
	d.DB.QueryRow(`SELECT position_u, hauteur_u FROM site_equipements WHERE id = 3`).Scan(&bas, &haut)
	if bas != 36 || haut != 2 {
		t.Errorf("placement de U36 à U37 : U%d sur %d", bas, haut)
	}
	// La fenêtre d'ajout ; celle de modification porte la hauteur de la baie.
	corps = envoyer("GET", "/sites/1/racks/33", nil, "marc").Body.String()
	ajout := corps[strings.Index(corps, `id="ajout"`):]
	if ajout = ajout[:strings.Index(ajout, "</dialog>")]; !strings.Contains(ajout, `name="a"`) || strings.Contains(ajout, `name="hauteur"`) {
		t.Error("formulaires sans la plage de U à U")
	}
	for _, a := range []string{"/reserve/2/retire", "/reserve/3/retire", "/unplace/3"} {
		if w := envoyer("POST", "/sites/1/racks/33"+a, url.Values{}, "marc"); w.Code != http.StatusSeeOther {
			t.Errorf("%s : %d", a, w.Code)
		}
	}
	if w := envoyer("POST", "/sites/1/racks/33/reserve/1/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Errorf("libération : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/racks/33/reserve/1/retire", url.Values{}, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("libération d'un espace déjà libéré : %d", w.Code)
	}
	if corps := envoyer("GET", "/sites/1/racks/33", nil, "marc").Body.String(); !strings.Contains(corps, "5/42U") || strings.Contains(corps, "Opérateur") {
		t.Error("espace libéré encore compté")
	}
	// Photos : une image passe, autre chose non ; elle est chiffrée sur disque.
	png := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{7}, 4000)...)
	photo := func(qui string, contenu []byte) *httptest.ResponseRecorder {
		var corps bytes.Buffer
		mw := multipart.NewWriter(&corps)
		p, _ := mw.CreateFormFile("photo", "baie.png")
		p.Write(contenu)
		mw.Close()
		r := httptest.NewRequest("POST", "/sites/1/racks/33/photos", &corps)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.AddCookie(&http.Cookie{Name: "relais_session", Value: "session-" + qui})
		w := httptest.NewRecorder()
		mux := http.NewServeMux()
		Register(mux, d)
		auth.Middleware(d, mux).ServeHTTP(w, r)
		return w
	}
	if w := photo("zoe", png); w.Code != http.StatusForbidden {
		t.Errorf("photo sans le droit : %d", w.Code)
	}
	if w := photo("marc", []byte("<html><script>alert(1)</script>")); w.Code != http.StatusBadRequest {
		t.Errorf("photo qui n'en est pas une : %d", w.Code)
	}
	if w := photo("marc", png); w.Code != http.StatusSeeOther {
		t.Fatalf("photo : %d\n%s", w.Code, w.Body)
	}
	var chemin string
	if err := d.DB.QueryRow(`SELECT chemin FROM site_baie_photos WHERE baie_id = 33 AND type = 'image/png' AND taille = ?`, len(png)).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	if brut, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))); err != nil || bytes.Contains(brut, png[:16]) {
		t.Errorf("photo en clair sur disque, ou illisible : %v", err)
	}
	w := envoyer("GET", "/sites/1/racks/33/photos/1", nil, "zoe")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), png) {
		t.Errorf("lecture de la photo : %d %s, %d octets", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	if w := envoyer("GET", "/sites/1/racks/32/photos/1", nil, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("photo par une autre baie : %d", w.Code)
	}
	if w := envoyer("GET", "/sites/2/racks/33/photos/1", nil, "bruno"); w.Code != http.StatusNotFound {
		t.Errorf("photo par un autre site : %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/racks/33/photos/1/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Errorf("retrait de la photo : %d", w.Code)
	}
	if w := envoyer("GET", "/sites/1/racks/33/photos/1", nil, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("photo retirée encore servie : %d", w.Code)
	}
	if _, err := os.Stat(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))); err != nil {
		t.Errorf("le fichier d'une photo retirée reste : %v", err)
	}
	// Retrait de la baie : ses équipements restent, hors baie.
	if w := envoyer("POST", "/sites/1/racks/33/retire", url.Values{}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE baie_id IS NOT NULL`); n != 0 {
		t.Error("équipements encore dans la baie retirée")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE retire_le IS NULL`); n != 3 {
		t.Error("équipements perdus avec la baie")
	}
}

// TestDeductionsDuReleve : ce que le relevé propose pour une fiche se
// déduit de ce que le boîtier a lu de l'hôte.
func TestDeductionsDuReleve(t *testing.T) {
	for fabricant, attendu := range map[string]string{
		"Axis Communications AB": "Axis", "Cisco Systems, Inc": "Cisco", "Ubiquiti Inc": "Ubiquiti", "NETGEAR": "NETGEAR",
		"Hangzhou Hikvision Digital Technology Co.,Ltd.": "Hikvision", "Hewlett Packard Enterprise": "HPE", "Dell Inc.": "Dell", "": "",
	} {
		if m := marqueCourte(fabricant); m != attendu {
			t.Errorf("marqueCourte(%q) = %q", fabricant, m)
		}
	}
	for _, c := range []struct{ description, marque, genre, attendu string }{
		{"AXIS M100 - 00005E005301", "Axis", "camera", "M100"}, {"AXIS M200-LV", "Axis", "camera", "M200-LV"},
		{"AXIS P7210 Group 3 - 00005E005302", "Axis", "camera", "P7210"}, {"Brickcom-50xA", "Brickcom", "camera", "50xA"},
		{"HP J9776A 2530-24G Switch, revision YA.16, ROM YA.15", "HPE", "reseau", "HP J9776A 2530-24G Switch"},
		{"Cisco IOS Software, C3750 Software (C3750-IPSERVICES-M), Version 12.2(25)SEB2", "Cisco", "reseau", "C3750"},
		{"FS728TLP", "NETGEAR", "reseau", "FS728TLP"}, {"", "Axis", "", ""},
	} {
		if m := modeleAnnonce(c.description, c.marque, c.genre); m != c.attendu {
			t.Errorf("modeleAnnonce(%q) = %q", c.description, m)
		}
	}
	for _, c := range []struct {
		fabricant, genre, description string
		ports                         []int
		attendu                       string
	}{
		{"Ampak Technology", "camera", "50xA", nil, "camera"}, {"NETGEAR", "reseau", "FS728TLP", []int{80}, "switch"},
		{"Cisco Systems", "reseau", "Cisco IOS Software, C2900 Software, router", nil, "routeur"}, {"Dell Inc.", "", "", []int{445}, "serveur"},
		{"Ubiquiti Inc", "", "", []int{22}, "autre"}, {"Cisco Systems, Inc", "", "", []int{23, 80}, "switch"},
	} {
		if x := typeDuReleve(c.fabricant, c.ports, c.genre, c.description); x != c.attendu {
			t.Errorf("typeDuReleve(%q, %q) = %q", c.fabricant, c.genre, x)
		}
	}
	if nomDuReleve("0022f481d227") != "" || nomDuReleve("cam-hall") != "cam-hall" {
		t.Error("nomDuReleve")
	}
}

// TestInterfaces : un équipement présent dans plusieurs réseaux n'a
// qu'une fiche ; chaque interface, ou port, occupe son adresse dans son
// réseau ; une adresse ne sert qu'une ligne.
func TestInterfaces(t *testing.T) {
	l, err := validerInterfaces([]Interface{{Nom: " Vlan1 ", Adresse: "10.0.1.1"}, {}, {Nom: "Vlan1", Adresse: "10.0.1.1"}, {Nom: "Gi1/0/1", Libelle: " Montée "}, {Adresse: "10.0.2.1"}})
	if err != nil || len(l) != 3 || l[0] != (Interface{Nom: "Vlan1", Adresse: "10.0.1.1"}) || l[1].Nom != "Gi1/0/1" || l[1].Libelle != "Montée" || l[2].Adresse != "10.0.2.1" {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := validerInterfaces([]Interface{{Nom: "Vlan1", Adresse: "pas-une-adresse"}}); err == nil {
		t.Fatal("adresse invalide acceptée")
	}
	if _, err := validerInterfaces([]Interface{{Nom: "Vlan1", Adresse: "10.0.1.1"}, {Nom: "Vlan2", Adresse: "10.0.1.1"}}); err == nil {
		t.Fatal("adresse sur deux interfaces acceptée")
	}
	routeur := Equipement{ID: 7, Nom: "RT-01", Adresse: "10.0.0.1", Interfaces: []Interface{{Nom: "LAN", Adresse: "10.0.0.1"}, {Nom: "OPT1", Adresse: "10.0.1.1"}, {Adresse: "10.0.1.9"}},
		AdressesPorts: []Interface{{Port: 4, Adresse: "10.0.2.4"}}}
	if a := routeur.Adresses(); len(a) != 4 || a[0] != "10.0.0.1" || a[3] != "10.0.2.4" {
		t.Fatalf("%v", a)
	}
	// Principale : l'adresse d'une ligne, à défaut la première.
	if p := (Equipement{Adresse: "10.0.2.4", Interfaces: routeur.Interfaces, AdressesPorts: routeur.AdressesPorts}).Principale(); p != "10.0.2.4" {
		t.Errorf("principale sur un port : %s", p)
	}
	if p := (Equipement{Adresse: "10.9.9.9", Interfaces: routeur.Interfaces}).Principale(); p != "10.0.0.1" {
		t.Errorf("principale disparue : %s", p)
	}
	if p := (Equipement{Adresse: "10.9.9.9"}).Principale(); p != "" {
		t.Errorf("principale sans ligne : %s", p)
	}
	o := Occuper(Reseau{SousReseau: "10.0.1.0/24", Passerelle: "10.0.1.1"}, []Equipement{routeur}, nil, nil)
	if o.Prises != 2 {
		t.Fatalf("prises : %d", o.Prises)
	}
	noms := map[string]string{}
	for _, a := range o.Connues {
		if a.EquipementID != 7 {
			t.Errorf("%+v", a)
		}
		noms[a.Adresse] = a.Nom
	}
	if noms["10.0.1.1"] != "RT-01 · OPT1" || noms["10.0.1.9"] != "RT-01" {
		t.Errorf("%v", noms)
	}
}

// TestFiltresDeLaListe : la liste des équipements porte de quoi la
// filtrer par recherche, type, marque et réseau.
func TestFiltresDeLaListe(t *testing.T) {
	routeur := Equipement{Nom: "RT-01", Type: "routeur", Marque: "ACME Réseaux", Adresse: "10.0.0.1", Interfaces: []Interface{{Nom: "OPT1", Adresse: "10.0.1.1"}}}
	reseaux := []Reseau{{ID: 3, SousReseau: "10.0.0.0/24"}, {ID: 5, SousReseau: "10.0.1.0/24"}}
	var vus []int64
	for _, a := range routeur.Adresses() {
		vus = append(vus, ReseauDe(reseaux, a).ID)
	}
	if len(vus) != 2 || vus[0] != 3 || vus[1] != 5 {
		t.Fatalf("%v", vus)
	}
	b, err := gabaritsFS.ReadFile("gabarits/equipements.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{`data-filtre`, `data-cle="type"`, `data-cle="marque"`, `data-cle="reseau"`, `data-t="`, `/static/js/filtre.js`} {
		if !strings.Contains(string(b), x) {
			t.Errorf("gabarit sans %s", x)
		}
	}
}
