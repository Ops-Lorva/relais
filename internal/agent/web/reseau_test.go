package web

import (
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

var alice = local.Identite{UtilisateurID: 7, Identifiant: "alice", Nom: "Alice Martin", Origine: "web"}

// demander envoie une requête au gestionnaire de la page, en technicien
// entré (alice, rangée dans le contexte comme le fait la session) et en
// français.
func demander(t *testing.T, h http.Handler, methode, cible string, corps io.Reader, typ string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(methode, cible, corps)
	if typ != "" {
		r.Header.Set("Content-Type", typ)
	}
	r.Header.Set("Accept-Language", "fr")
	r = r.WithContext(avecIdentite(r.Context(), alice))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func poster(t *testing.T, h http.Handler, cible string, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	return demander(t, h, "POST", cible, strings.NewReader(v.Encode()), "application/x-www-form-urlencoded")
}

func fauxReseau() *local.Faux {
	return &local.Faux{
		ListeInterfaces: []string{"eth0", "eth1"},
		ListeVLANs:      []int{20, 30},
		ListeProfils: agentproto.Profils{Version: 2, Liste: []agentproto.Profil{{
			Nom: "atelier", Version: 2,
			Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24", "198.51.100.10/24"}, Vitesse: 100, Duplex: "full"}},
			VLANs:      []agentproto.VLANProfil{{ID: 20, Parent: "eth0", Mode: "dhcp", MTU: 1496}},
			Routes:     []agentproto.Route{{Reseau: "203.0.113.0/24", Via: "192.0.2.254", Interface: "eth0"}},
			Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
			DNS:        []string{"192.0.2.53"},
		}, {Nom: "dhcp", Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "dhcp"}}}}},
		EtatProfil: agentproto.ProfilEtat{Nom: "dhcp", Etat: "actif"},
		EtatWifi:   agentproto.EtatWifi{SSID: "Relais", Source: "hub", Clients: 2, Actif: true},
		EtatBoitier: agentproto.Etat{Reseau: agentproto.Reseau{Adresses: []string{"192.0.2.10/24"}, Passerelle: "192.0.2.1",
			Voisins: []agentproto.Voisin{{Nom: "sw-coeur", Port: "Gi1/0/12", Protocole: "lldp", Adresse: "192.0.2.2"}}}},
	}
}

func TestPagesTechnicienSansSessionVersConnexion(t *testing.T) {
	h := Nouveau(fauxReseau(), t.TempDir())
	for _, c := range []string{"GET /reseau", "GET /reseau/profil", "POST /reseau/activer", "GET /console", "GET /ws/terminal",
		"GET /fichiers", "GET /fichiers/captures/a.pcapng", "POST /fichiers/echange", "GET /outils", "POST /outils/ping", "GET /outils/flux/x", "GET /outils/outils.js"} {
		methode, cible, _ := strings.Cut(c, " ")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(methode, cible, nil))
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/connexion?suite=") {
			t.Errorf("%s : %d %s", c, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestPageReseau(t *testing.T) {
	f := fauxReseau()
	h := Nouveau(f, t.TempDir())
	w := demander(t, h, "GET", "/reseau", nil, "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	contient(t, w.Body.String(), "atelier", "192.0.2.10/24", "192.0.2.1", "sw-coeur", "Gi1/0/12",
		`action="/reseau/activer"`, `href="/reseau/profil?nom=atelier"`,
		"Relais", i18n.T("fr", "box.network.wifi.managed"))
	// Wi‑Fi géré par le hub : aucun formulaire pour le changer.
	if strings.Contains(w.Body.String(), `action="/reseau/wifi"`) {
		t.Fatal("formulaire Wi‑Fi alors que le hub le gère")
	}
	f.EtatWifi.Source = "local"
	contient(t, demander(t, h, "GET", "/reseau", nil, "").Body.String(), `action="/reseau/wifi"`)
}

func TestEditeurProfilChoix(t *testing.T) {
	f := fauxReseau()
	h := Nouveau(f, t.TempDir())
	w := demander(t, h, "GET", "/reseau/profil?nom=atelier", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	corps := w.Body.String()
	// Interfaces et VLAN choisis dans des listes, valeurs du profil
	// sélectionnées.
	contient(t, corps,
		`<select name="if.eth0.mode"`, `<option value="fixe" selected>`,
		`<select name="if.eth1.mode"`,
		`<option value="100-full" selected>`,
		`<select name="vlan.0.parent"`, `<option value="eth0" selected>eth0</option>`, `<option value="eth1">eth1</option>`,
		`<datalist id="vlans"><option value="20"><option value="30"></datalist>`,
		`<select name="passerelle.interface"`, `<option value="eth0.20">eth0.20</option>`,
		`<select name="route.0.interface"`,
		"192.0.2.10/24\n198.51.100.10/24", "1496", "203.0.113.0/24", "192.0.2.254")

	// Enregistrer : le profil lu du formulaire part au service.
	v := url.Values{
		"nom":          {"atelier"},
		"if.eth0.mode": {"fixe"}, "if.eth0.adresses": {"192.0.2.10/24\r\n 198.51.100.10/24 \r\n"}, "if.eth0.mtu": {""}, "if.eth0.vitesse": {"1000-full"},
		"if.eth1.mode": {"absente"},
		"vlan.0.id":    {"20"}, "vlan.0.parent": {"eth0"}, "vlan.0.mode": {"fixe"}, "vlan.0.adresses": {"203.0.113.5/28"}, "vlan.0.mtu": {"1496"},
		"vlan.1.id": {""}, "vlan.1.parent": {"eth0"}, "vlan.1.mode": {"dhcp"},
		"route.0.reseau": {"198.51.100.0/24"}, "route.0.via": {"192.0.2.254"}, "route.0.interface": {"eth0"},
		"route.1.reseau":     {""},
		"passerelle.adresse": {"192.0.2.1"}, "passerelle.interface": {"eth0"},
		"dns": {"192.0.2.53\n198.51.100.53"},
	}
	w = poster(t, h, "/reseau/profil", v)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/reseau" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	l, _ := f.Profils()
	p := l.Liste[0]
	if p.Nom != "atelier" || len(p.Interfaces) != 1 || p.Interfaces[0].Vitesse != 1000 || p.Interfaces[0].Duplex != "full" ||
		!slices.Equal(p.Interfaces[0].Adresses, []string{"192.0.2.10/24", "198.51.100.10/24"}) ||
		len(p.VLANs) != 1 || p.VLANs[0].Adresses[0] != "203.0.113.5/28" || p.VLANs[0].MTU != 1496 ||
		len(p.Routes) != 1 || p.Passerelle == nil || p.Passerelle.Adresse != "192.0.2.1" || len(p.DNS) != 2 {
		t.Fatalf("profil %+v", p)
	}
	// Saisie impossible à lire : le formulaire revient avec un message,
	// rien n'est enregistré.
	v.Set("if.eth0.mtu", "beaucoup")
	n := len(f.Journaux())
	w = poster(t, h, "/reseau/profil", v)
	if w.Code != http.StatusUnprocessableEntity || len(f.Journaux()) != n {
		t.Fatalf("%d %v", w.Code, f.Journaux())
	}
	contient(t, w.Body.String(), `<select name="if.eth0.mode"`)
	// Nouveau profil : formulaire vide, toutes les interfaces proposées.
	contient(t, demander(t, h, "GET", "/reseau/profil", nil, "").Body.String(), `name="nom" value=""`, `<select name="if.eth1.mode"`)
}

func TestActiverConfirmer(t *testing.T) {
	f := fauxReseau()
	h := Nouveau(f, t.TempDir())
	w := poster(t, h, "/reseau/activer", url.Values{"nom": {"atelier"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%d", w.Code)
	}
	if _, e := f.Profils(); e.Nom != "atelier" || e.Etat != "essai" {
		t.Fatalf("%+v", e)
	}
	// En essai : confirmer est proposé, avec le délai.
	contient(t, demander(t, h, "GET", "/reseau", nil, "").Body.String(), `action="/reseau/confirmer"`, template.HTMLEscapeString(i18n.T("fr", "box.network.trial", "atelier")))
	if w := poster(t, h, "/reseau/confirmer", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("%d", w.Code)
	}
	if _, e := f.Profils(); e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	// Plus d'essai : la confirmation est refusée, la page le dit.
	w = poster(t, h, "/reseau/confirmer", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
	if w := poster(t, h, "/reseau/activer", url.Values{"nom": {"inconnu"}}); w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
}

func TestWifiLocal(t *testing.T) {
	f := fauxReseau()
	f.EtatWifi.Source = "local"
	h := Nouveau(f, t.TempDir())
	if w := poster(t, h, "/reseau/wifi", url.Values{"ssid": {"Atelier"}, "mdp": {"mot-de-passe"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("%d", w.Code)
	}
	if f.Wifi().SSID != "Atelier" {
		t.Fatal("Wi‑Fi non changé")
	}
	f.EtatWifi.Source = "hub"
	w := poster(t, h, "/reseau/wifi", url.Values{"ssid": {"Autre"}, "mdp": {"mot-de-passe"}})
	if w.Code != http.StatusConflict || f.Wifi().SSID != "Atelier" {
		t.Fatalf("%d %+v", w.Code, f.Wifi())
	}
	contient(t, w.Body.String(), i18n.T("fr", "box.network.wifi.managed"))
}

// TestClesComposees : les clés que les gabarits technicien composent
// ({{t (print …)}}) et les titres de page existent ; les littérales sont
// relevées par TestCataloguesAgent.
func TestClesComposees(t *testing.T) {
	for _, c := range []string{"box.network.state.actif", "box.network.state.essai", "box.network.state.retour", "box.network.state.echec",
		"box.network.mode.absente", "box.network.mode.dhcp", "box.network.mode.fixe", "box.network.mode.aucun",
		"box.files.folder.echange", "box.files.folder.depots", "box.files.folder.captures",
		"box.tools.capture", "box.tools.scan", "box.tools.ping", "box.tools.traceroute", "box.tools.dns",
		"box.tools.scan.decouverte", "box.tools.scan.ports-courants", "box.tools.scan.ssh-telnet",
		"box.network.title", "box.network.new", "box.network.edit.title", "box.console.title", "box.files.title", "box.tools.title"} {
		if !i18n.Connue(c) {
			t.Errorf("clé %s inconnue", c)
		}
	}
}

// TestPageReseauWifiCoupe : Wi‑Fi de gestion coupé par le hub, la page le
// dit sobrement, sans compte de clients ni formulaire.
func TestPageReseauWifiCoupe(t *testing.T) {
	f := fauxReseau()
	f.EtatWifi = agentproto.EtatWifi{SSID: "Relais", Source: "hub", Desactive: true}
	corps := demander(t, Nouveau(f, t.TempDir()), "GET", "/reseau", nil, "").Body.String()
	contient(t, corps, i18n.T("fr", "box.network.wifi.off"))
	if strings.Contains(corps, i18n.T("fr", "box.network.wifi.clients")) || strings.Contains(corps, `action="/reseau/wifi"`) {
		t.Fatalf("page :\n%s", corps)
	}
}
