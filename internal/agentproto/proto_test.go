package agentproto

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/pin"
)

func TestTrameAllerRetour(t *testing.T) {
	b := EncoderTrame(7, []byte("show ver\r"))
	canal, p, err := DecoderTrame(b)
	if err != nil {
		t.Fatal(err)
	}
	if canal != 7 || !bytes.Equal(p, []byte("show ver\r")) {
		t.Fatalf("canal=%d charge=%q", canal, p)
	}
}

func TestTrameTropCourte(t *testing.T) {
	if _, _, err := DecoderTrame([]byte{0, 0, 7}); err == nil {
		t.Fatal("erreur attendue pour une trame de 3 octets")
	}
}

func TestMessageAllerRetour(t *testing.T) {
	o := OuvrirFlux{Canal: 3, Type: "console", Port: "console1", Cols: 120, Lignes: 32}
	m, err := Nouveau(TFluxOuvrir, o)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, attendu := range []string{`"type":"flux.ouvrir"`, `"port":"console1"`} {
		if !strings.Contains(s, attendu) {
			t.Fatalf("%s absent de %s", attendu, s)
		}
	}
	var m2 Message
	if err := json.Unmarshal(b, &m2); err != nil {
		t.Fatal(err)
	}
	if m2.Type != TFluxOuvrir {
		t.Fatalf("type %q", m2.Type)
	}
	var o2 OuvrirFlux
	if err := m2.Lire(&o2); err != nil {
		t.Fatal(err)
	}
	if o2 != o {
		t.Fatalf("relu %+v, attendu %+v", o2, o)
	}
}

func TestNormaliserCode(t *testing.T) {
	if got := NormaliserCode(" k7q4-9mzt "); got != "K7Q49MZT" {
		t.Fatalf("got %q", got)
	}
}

// allerRetour serializes v into a message of type ty, reads it back into
// relu and returns the JSON of the data.
func allerRetour(t *testing.T, ty string, v, relu any) string {
	t.Helper()
	m, err := Nouveau(ty, v)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var m2 Message
	if err := json.Unmarshal(b, &m2); err != nil {
		t.Fatal(err)
	}
	if m2.Type != ty {
		t.Fatalf("type %q, attendu %q", m2.Type, ty)
	}
	if err := m2.Lire(relu); err != nil {
		t.Fatal(err)
	}
	return string(m2.Data)
}

func contient(t *testing.T, s string, attendus ...string) {
	t.Helper()
	for _, a := range attendus {
		if !strings.Contains(s, a) {
			t.Errorf("%s absent de %s", a, s)
		}
	}
}

func TestTunnelAllerRetour(t *testing.T) {
	v := Tunnel{
		Version: 3, IP: "10.77.0.4", Reseau: "10.77.0.0/24",
		WireGuard: ConfigWG{ClePublique: "cle", PointAcces: "hub.example.test", Port: 51820, IPsAutorisees: []string{"10.77.0.1/32"}},
		URLAgent:  "http://10.77.0.1:8444/agent/v1", URLSecours: "https://relais.example.test/agent/v1",
	}
	var relu Tunnel
	s := allerRetour(t, TTunnel, v, &relu)
	contient(t, s, `"version":3`, `"ip":"10.77.0.4"`, `"reseau":"10.77.0.0/24"`, `"wireguard":{`, `"url_agent":`, `"url_secours":`)
	if relu.IP != v.IP || relu.WireGuard.Port != 51820 || relu.URLSecours != v.URLSecours || len(relu.WireGuard.IPsAutorisees) != 1 {
		t.Fatalf("relu %+v", relu)
	}
	var ok TunnelOK
	contient(t, allerRetour(t, TTunnelOK, TunnelOK{Version: 3, IP: "10.77.0.4"}, &ok), `"version":3`, `"ip":"10.77.0.4"`)
}

func TestTechniciensAllerRetour(t *testing.T) {
	v := Techniciens{Version: 2, Liste: []Technicien{{
		UtilisateurID: 7, Identifiant: "jdupont", Nom: "Jeanne Dupont",
		KDF:       pin.Parametres{Algo: "argon2id", Sel: []byte("0123456789abcdef"), Memoire: 19456, Temps: 2, Parallele: 1},
		Empreinte: "AAEC",
	}}}
	var relu Techniciens
	s := allerRetour(t, TTechniciens, v, &relu)
	contient(t, s, `"version":2`, `"liste":[`, `"utilisateur_id":7`, `"identifiant":"jdupont"`, `"nom":"Jeanne Dupont"`,
		`"kdf":{"algo":"argon2id","sel":"MDEyMzQ1Njc4OWFiY2RlZg==","m":19456,"t":2,"p":1}`, `"empreinte":"AAEC"`)
	if len(relu.Liste) != 1 || string(relu.Liste[0].KDF.Sel) != "0123456789abcdef" || relu.Liste[0].Empreinte != "AAEC" {
		t.Fatalf("relu %+v", relu)
	}
	var ok TechniciensOK
	contient(t, allerRetour(t, TTechniciensOK, TechniciensOK{Version: 2}, &ok), `"version":2`)
}

func TestModeTechnicienAllerRetour(t *testing.T) {
	v := ModeTechnicien{UtilisateurID: 0, Identifiant: "inconnu", Action: "refus", Origine: "ssh", Quand: 1796227200}
	var relu ModeTechnicien
	s := allerRetour(t, TTechnicien, v, &relu)
	contient(t, s, `"utilisateur_id":0`, `"identifiant":"inconnu"`, `"action":"refus"`, `"origine":"ssh"`, `"quand":1796227200`)
	if relu != v {
		t.Fatalf("relu %+v", relu)
	}
}

func TestFichierPreparerAllerRetour(t *testing.T) {
	v := FichierPreparer{ID: 12, Nom: "c9200.bin", Taille: 1 << 30, SHA512: "ab", MD5: "cd", Jusqua: 1796234400}
	var relu FichierPreparer
	s := allerRetour(t, TFichierPreparer, v, &relu)
	contient(t, s, `"id":12`, `"nom":"c9200.bin"`, `"taille":1073741824`, `"sha512":"ab"`, `"md5":"cd"`, `"jusqua":1796234400`)
	if relu != v {
		t.Fatalf("relu %+v", relu)
	}
	var pret FichierPret
	contient(t, allerRetour(t, TFichierPret, FichierPret{ID: 12, Nom: "c9200.bin"}, &pret), `"id":12`, `"nom":"c9200.bin"`)
	var erreur FichierErreur
	contient(t, allerRetour(t, TFichierErreur, FichierErreur{ID: 12, Raison: "empreinte"}, &erreur), `"raison":"empreinte"`)
}

func TestEtatTunnelEtFichiers(t *testing.T) {
	b, err := json.Marshal(Etat{})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "tunnel") || strings.Contains(s, "fichiers") {
		t.Fatalf("état J1 alourdi : %s", s)
	}
	e := Etat{
		Tunnel:   &EtatTunnel{Actif: false, Handshake: 0, Cause: "udp_bloque"},
		Fichiers: []FichierLocal{{ID: 12, Nom: "c9200.bin", Taille: 10, SHA512: "ab", Jusqua: 1796234400}},
	}
	b, err = json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	contient(t, string(b), `"tunnel":{"actif":false,"handshake":0,"cause":"udp_bloque"}`,
		`"fichiers":[{"id":12,"nom":"c9200.bin","taille":10,"sha512":"ab","jusqua":1796234400}]`)
}

func TestReglagesSansPINTechnicien(t *testing.T) {
	b, err := json.Marshal(Reglages{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "pin_technicien") {
		t.Fatalf("pin_technicien encore sérialisé : %s", b)
	}
	b, err = json.Marshal(ReponseAppairage{URLSecours: "https://relais.example.test/agent/v1"})
	if err != nil {
		t.Fatal(err)
	}
	contient(t, string(b), `"url_secours":"https://relais.example.test/agent/v1"`)
}

func TestProfilsAllerRetour(t *testing.T) {
	v := Profils{Version: 4, Prevu: "atelier", Liste: []Profil{{
		Nom: "atelier", Version: 2,
		Interfaces: []InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24", "198.51.100.10/24"}, MTU: 1500, Vitesse: 100, Duplex: "full"}},
		VLANs:      []VLANProfil{{ID: 20, Parent: "eth0", Mode: "fixe", Adresses: []string{"203.0.113.5/28"}, MTU: 1496}},
		Routes:     []Route{{Reseau: "198.51.100.0/24", Via: "192.0.2.254", Interface: "eth0"}},
		Passerelle: &Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
		DNS:        []string{"192.0.2.53"},
	}}}
	var relu Profils
	s := allerRetour(t, TProfils, v, &relu)
	contient(t, s, `"version":4`, `"prevu":"atelier"`, `"liste":[`, `"interfaces":[{"nom":"eth0","mode":"fixe","adresses":["192.0.2.10/24","198.51.100.10/24"],"mtu":1500,"vitesse":100,"duplex":"full"}]`,
		`"vlans":[{"id":20,"parent":"eth0","mode":"fixe","adresses":["203.0.113.5/28"],"mtu":1496}]`,
		`"routes":[{"reseau":"198.51.100.0/24","via":"192.0.2.254","interface":"eth0"}]`,
		`"passerelle":{"adresse":"192.0.2.1","interface":"eth0"}`, `"dns":["192.0.2.53"]`)
	if !reflect.DeepEqual(relu, v) {
		t.Fatalf("relu %+v", relu)
	}
	var ok ProfilsOK
	contient(t, allerRetour(t, TProfilsOK, ProfilsOK{Version: 4}, &ok), `"version":4`)
	var loc Profil
	contient(t, allerRetour(t, TProfilLocal, v.Liste[0], &loc), `"nom":"atelier"`, `"version":2`)

	b, _ := json.Marshal(Profil{Nom: "dhcp"})
	if strings.Contains(string(b), "passerelle") {
		t.Fatalf("passerelle absente sérialisée : %s", b)
	}
}

func TestProfilActiverEtatAllerRetour(t *testing.T) {
	a := ProfilActiver{Nom: "atelier", Confirmation: "hub", Demande: 1796227200}
	var ra ProfilActiver
	contient(t, allerRetour(t, TProfilActiver, a, &ra), `"nom":"atelier"`, `"confirmation":"hub"`, `"demande":1796227200`)
	if ra != a {
		t.Fatalf("relu %+v", ra)
	}
	c := ProfilConfirmer{Nom: "atelier", Demande: 1796227200}
	var rc ProfilConfirmer
	contient(t, allerRetour(t, TProfilConfirmer, c, &rc), `"nom":"atelier"`, `"demande":1796227200`)
	if rc != c {
		t.Fatalf("relu %+v", rc)
	}
	e := ProfilEtat{Nom: "atelier", Etat: "retour", Raison: "passerelle injoignable", Depuis: 1796227290, Precedent: "dhcp"}
	var re ProfilEtat
	contient(t, allerRetour(t, TProfilEtat, e, &re), `"nom":"atelier"`, `"etat":"retour"`, `"raison":"passerelle injoignable"`, `"depuis":1796227290`, `"precedent":"dhcp"`)
	if re != e {
		t.Fatalf("relu %+v", re)
	}
}

func TestClesSSHAllerRetour(t *testing.T) {
	v := ClesSSH{Version: 3, Cles: []CleSSH{{UtilisateurID: 7, Identifiant: "jdupont", Nom: "Jeanne Dupont", Ligne: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA", Empreinte: "SHA256:abc"}}}
	var relu ClesSSH
	contient(t, allerRetour(t, TClesSSH, v, &relu), `"version":3`, `"cles":[{"utilisateur_id":7,"identifiant":"jdupont","nom":"Jeanne Dupont","ligne":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA","empreinte":"SHA256:abc"}]`)
	if !reflect.DeepEqual(relu, v) {
		t.Fatalf("relu %+v", relu)
	}
	var ok ClesSSHOK
	contient(t, allerRetour(t, TClesSSHOK, ClesSSHOK{Version: 3}, &ok), `"version":3`)
	c := SSHConnexion{UtilisateurID: 7, Empreinte: "SHA256:abc", Origine: "192.0.2.40", Action: "entree", Quand: 1796227200}
	var rc SSHConnexion
	contient(t, allerRetour(t, TSSHConnexion, c, &rc), `"utilisateur_id":7`, `"empreinte":"SHA256:abc"`, `"origine":"192.0.2.40"`, `"action":"entree"`, `"quand":1796227200`)
	if rc != c {
		t.Fatalf("relu %+v", rc)
	}
}

func TestSessionLocaleJSON(t *testing.T) {
	v := SessionLocale{Port: "console1", UtilisateurID: 7, Identifiant: "jdupont", Debut: 1796227200, Fin: 1796227800, Octets: 4096}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	contient(t, string(b), `"port":"console1"`, `"utilisateur_id":7`, `"identifiant":"jdupont"`, `"debut":1796227200`, `"fin":1796227800`, `"octets":4096`)
	var relu SessionLocale
	if err := json.Unmarshal(b, &relu); err != nil || relu != v {
		t.Fatalf("relu %+v %v", relu, err)
	}
}

// TestEtatJalon3: the milestone 3 fields are optional in both directions
// — a J2 state can be read back, a J3 state without them stays that of J2.
func TestEtatJalon3(t *testing.T) {
	j2 := `{"ports":[{"id":"console1","nom":"FTDI","adaptateur":true,"repond":false,"vitesse":9600,"serie":""}],` +
		`"reseau":{"profil":"","adresses":["192.0.2.10/24"],"passerelle":"192.0.2.1","voisin":{"nom":"sw1","port":"Gi1/0/1","protocole":"cdp"}},` +
		`"equipements":[],"tunnel":{"actif":true,"handshake":1,"cause":""}}`
	var e Etat
	if err := json.Unmarshal([]byte(j2), &e); err != nil {
		t.Fatal(err)
	}
	if e.Profil != nil || e.Wifi != nil || e.Reglages != nil || e.Reseau.Voisins != nil || e.Reseau.Voisin.Nom != "sw1" {
		t.Fatalf("relu %+v", e)
	}
	b, _ := json.Marshal(Etat{})
	for _, absent := range []string{`"profil":{`, `"wifi"`, `"reglages"`, `"voisins"`, `"vitesse_auto"`} {
		if strings.Contains(string(b), absent) {
			t.Fatalf("%s sérialisé dans un état vide : %s", absent, b)
		}
	}
	b, _ = json.Marshal(Port{ID: "console1"})
	if strings.Contains(string(b), "vitesse_auto") {
		t.Fatalf("vitesse_auto sérialisée : %s", b)
	}
	b, _ = json.Marshal(Voisin{Nom: "sw1"})
	for _, absent := range []string{"adresse", "modele", "capacites", "\"vu\""} {
		if strings.Contains(string(b), absent) {
			t.Fatalf("%s sérialisé : %s", absent, b)
		}
	}

	e = Etat{
		Reseau:   Reseau{Voisins: []Voisin{{Nom: "sw1", Port: "Gi1/0/1", Protocole: "lldp", Adresse: "192.0.2.2", Modele: "C9200", Capacites: "bridge,router", Vu: 1796227200}}},
		Ports:    []Port{{ID: "console1", Vitesse: 115200, VitesseAuto: true}},
		Profil:   &ProfilEtat{Nom: "atelier", Etat: "essai", Depuis: 1796227200, Precedent: "dhcp"},
		Wifi:     &EtatWifi{SSID: "Relais-07", Source: "hub", Clients: 2, Actif: true},
		Reglages: &EtatReglages{Version: 7, Applique: false, Erreur: "fuseau inconnu"},
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	contient(t, string(b), `"voisins":[{"nom":"sw1","port":"Gi1/0/1","protocole":"lldp","adresse":"192.0.2.2","modele":"C9200","capacites":"bridge,router","vu":1796227200}]`,
		`"vitesse_auto":true`, `"profil":{"nom":"atelier","etat":"essai"`, `"wifi":{"ssid":"Relais-07","source":"hub","clients":2,"actif":true}`,
		`"reglages":{"version":7,"applique":false,"erreur":"fuseau inconnu"}`)
}

// TestWifiDesactiveFacultatif: wifi_desactive is only serialized when
// true; absent (old hub), the management Wi‑Fi is enabled. Same for
// etat.wifi.desactive.
func TestWifiDesactiveFacultatif(t *testing.T) {
	b, err := json.Marshal(Reglages{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "wifi_desactive") {
		t.Fatalf("wifi_desactive sérialisé à faux : %s", b)
	}
	var r Reglages
	if err := json.Unmarshal([]byte(`{"version":3,"wifi_nom":"Relais"}`), &r); err != nil || r.WifiDesactive {
		t.Fatalf("%v %+v", err, r)
	}
	b, _ = json.Marshal(Reglages{Version: 4, WifiDesactive: true})
	contient(t, string(b), `"wifi_desactive":true`)
	b, _ = json.Marshal(EtatWifi{SSID: "Relais", Source: "hub", Desactive: true})
	contient(t, string(b), `"actif":false,"desactive":true`)
	b, _ = json.Marshal(EtatWifi{SSID: "Relais", Source: "hub", Actif: true})
	if strings.Contains(string(b), "desactive") {
		t.Fatalf("desactive sérialisé à faux : %s", b)
	}
}

// TestFluxShellEtTCP: flux.ouvrir carries the shell or tcp type; the
// target is only serialized for tcp, and a J3 hub (without target) can be
// read back.
func TestFluxShellEtTCP(t *testing.T) {
	o := OuvrirFlux{Canal: 5, Type: TypeTCP, Cible: CibleSSH}
	var relu OuvrirFlux
	contient(t, allerRetour(t, TFluxOuvrir, o, &relu), `"type":"tcp"`, `"cible":"127.0.0.1:22"`)
	if relu != o {
		t.Fatalf("relu %+v", relu)
	}
	b, _ := json.Marshal(OuvrirFlux{Canal: 6, Type: TypeShell, Cols: 80, Lignes: 24})
	if strings.Contains(string(b), "cible") {
		t.Fatalf("cible sérialisée hors tcp : %s", b)
	}
	contient(t, string(b), `"type":"shell"`)
	if TypeConsole != "console" || CibleSSH != "127.0.0.1:22" {
		t.Fatal("constantes des flux")
	}
}

// TestPortHostnameOmis: the name read from the prompt (agent 0.7.0) is
// only serialized if it is known; a 0.6.1 hub, whose Port lacks the
// field, reads the state of a 0.7.0 agent without error.
func TestPortHostnameOmis(t *testing.T) {
	b, _ := json.Marshal(Port{ID: "console1", Nom: "FTDI FT232R USB UART", Adaptateur: true})
	if strings.Contains(string(b), "hostname") {
		t.Fatalf("hostname sérialisé vide : %s", b)
	}
	p := Port{ID: "console1", Nom: "FTDI FT232R USB UART", Adaptateur: true, Repond: true, Vitesse: 9600, Hostname: "sw-acces-01"}
	m, err := Nouveau(TEtat, Etat{Ports: []Port{p}})
	if err != nil {
		t.Fatal(err)
	}
	contient(t, string(m.Data), `"hostname":"sw-acces-01"`)
	var e Etat
	if err := m.Lire(&e); err != nil || len(e.Ports) != 1 || e.Ports[0] != p {
		t.Fatalf("relu %+v %v", e, err)
	}
	// Port as the 0.6.1 hub declares it.
	type port061 struct {
		ID          string `json:"id"`
		Nom         string `json:"nom"`
		Adaptateur  bool   `json:"adaptateur"`
		Repond      bool   `json:"repond"`
		Vitesse     int    `json:"vitesse"`
		Serie       string `json:"serie"`
		VitesseAuto bool   `json:"vitesse_auto,omitempty"`
	}
	var ancien struct {
		Ports []port061 `json:"ports"`
	}
	if err := m.Lire(&ancien); err != nil || len(ancien.Ports) != 1 || ancien.Ports[0].ID != "console1" || ancien.Ports[0].Vitesse != 9600 {
		t.Fatalf("hub 0.6.1 : %+v %v", ancien, err)
	}
}

// TestCibleValide: a tcp stream targets the box's sshd (CibleSSH) or the
// private address of a device (RFC 1918, ULA for IPv6), in its canonical
// form (CibleAdresse), port 1 to 65535; never the Internet, a host name,
// an IPv4-mapped IPv6 address, a zone, loopback, link-local or multicast.
func TestCibleValide(t *testing.T) {
	if c := CibleAdresse(netip.MustParseAddr("192.0.2.10"), 22); c != "192.0.2.10:22" {
		t.Fatalf("CibleAdresse = %q", c)
	}
	if c := CibleAdresse(netip.MustParseAddr("::ffff:192.0.2.10"), 2222); c != "192.0.2.10:2222" {
		t.Fatalf("CibleAdresse mappée = %q", c)
	}
	if c := CibleAdresse(netip.MustParseAddr("2001:db8::10"), 22); c != "[2001:db8::10]:22" {
		t.Fatalf("CibleAdresse IPv6 = %q", c)
	}
	for c, ok := range map[string]bool{
		CibleSSH:             true,
		"10.0.0.1:22":        true,
		"10.255.255.254:22":  true,
		"172.16.0.1:22":      true,
		"172.31.255.1:2222":  true,
		"192.168.1.10:22":    true,
		"192.168.1.10:65535": true,
		"192.168.1.10:1":     true,
		"[fd12:3456::10]:22": true,
		"[fc00::1]:22":       true,

		// Any address the box routes to, the Internet included: the
		// box's routing decides (web screen of a public address).
		"192.0.2.10:22":         true,
		"198.51.100.21:22":      true,
		"203.0.113.31:2222":     true,
		"8.8.8.8:53":            true,
		"1.1.1.1:443":           true,
		"74.95.233.166:80":      true,
		"172.15.255.1:22":       true,
		"100.64.0.1:22":         true,
		"[2001:db8::10]:22":     true,
		"[2606:4700::1111]:443": true,
		"[fe00::1]:22":          true,

		"":                      false,
		"127.0.0.1:2222":        false,
		"127.0.0.2:22":          false,
		"[::1]:22":              false,
		"0.0.0.0:22":            false,
		"[::]:22":               false,
		"10.0.0.1:0":            false,
		"10.0.0.1:65536":        false,
		"10.0.0.1":              false,
		"10.0.0.1:":             false,
		"10.0.0.1:ssh":          false,
		"sw-acces-01:22":        false,
		"localhost:22":          false,
		"[::ffff:10.0.0.1]:22":  false,
		"[::ffff:127.0.0.1]:22": false,
		"[fe80::1%eth0]:22":     false,
		"[fd00::1%eth0]:22":     false,
		"[fe80::1]:22":          false,
		"169.254.0.1:22":        false,
		"224.0.0.1:22":          false,
		"[ff02::1]:22":          false,
		"255.255.255.255:22":    false,
		"010.0.0.1:22":          false,
		" 10.0.0.1:22":          false,
		"10.0.0.1:022":          false,
	} {
		if got := CibleValide(c); got != ok {
			t.Errorf("CibleValide(%q) = %v, attendu %v", c, got, ok)
		}
	}
}

// TestAdressePrivee: the rule of CibleValide, shared with the hub.
func TestAdressePrivee(t *testing.T) {
	for a, ok := range map[string]bool{
		"10.1.2.3": true, "172.20.0.1": true, "192.168.0.1": true, "fd00::1": true,
		"192.0.2.1": false, "100.64.0.1": false, "127.0.0.1": false, "169.254.1.1": false,
		"::ffff:10.1.2.3": false, "fe80::1": false, "2001:db8::1": false, "0.0.0.0": false,
	} {
		if got := AdressePrivee(netip.MustParseAddr(a)); got != ok {
			t.Errorf("AdressePrivee(%s) = %v, attendu %v", a, got, ok)
		}
	}
}

// TestAdresseJoignable: the rule of CibleValide and of the web screen:
// any unicast address, private or public, never the box's own loopback,
// link-local, multicast, broadcast or unspecified addresses.
func TestAdresseJoignable(t *testing.T) {
	for a, ok := range map[string]bool{
		"10.1.2.3": true, "192.168.0.1": true, "fd00::1": true, "74.95.233.166": true, "8.8.8.8": true,
		"100.64.0.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "::1": false, "169.254.169.254": false, "fe80::1": false, "fe80::1%eth0": false,
		"224.0.0.1": false, "ff02::1": false, "255.255.255.255": false, "0.0.0.0": false, "::": false,
		"::ffff:10.1.2.3": false, "::ffff:127.0.0.1": false,
		// IPv6 forms that translate to an IPv4 address follow that address.
		"::127.0.0.1": false, "64:ff9b::7f00:1": false, "64:ff9b::a9fe:a9fe": false, "2002:7f00:1::1": false,
		"2002:a9fe:a9fe::1": false, "2002:ffff:ffff::1": false,
		"::808:808": true, "64:ff9b::808:808": true, "2002:808:808::1": true,
		// Unusual but routable ranges stay reachable.
		"240.0.0.1": true, "198.18.0.1": true, "100.64.0.2": true, "0.1.2.3": true,
	} {
		if got := AdresseJoignable(netip.MustParseAddr(a)); got != ok {
			t.Errorf("AdresseJoignable(%s) = %v, attendu %v", a, got, ok)
		}
	}
}

// TestOutilsAllerRetour: outil.lancer, outil.ligne, outil.arreter and
// outil.fin, with the result of a scan and the refusal of a request.
func TestOutilsAllerRetour(t *testing.T) {
	l := OutilLancer{ID: "o-1", Type: OutilPing, Params: map[string]string{"cible": "192.0.2.1", "nombre": "4"}, UtilisateurID: 7}
	var rl OutilLancer
	contient(t, allerRetour(t, TOutilLancer, l, &rl), `"id":"o-1"`, `"type":"ping"`, `"params":{"cible":"192.0.2.1","nombre":"4"}`, `"utilisateur_id":7`)
	if !reflect.DeepEqual(rl, l) {
		t.Fatalf("relu %+v", rl)
	}
	var ra OutilArreter
	contient(t, allerRetour(t, TOutilArreter, OutilArreter{ID: "o-1"}, &ra), `"id":"o-1"`)
	var rli OutilLigne
	contient(t, allerRetour(t, TOutilLigne, OutilLigne{ID: "o-1", Ligne: "64 bytes from 192.0.2.1"}, &rli), `"id":"o-1"`, `"ligne":"64 bytes from 192.0.2.1"`)

	f := OutilFin{ID: "o-2", Resultat: &ResultatOutil{Type: OutilScan, Debut: 1796227200, Fin: 1796227260,
		Hotes: []HoteScan{{IP: "192.0.2.2", MAC: "00:11:22:33:44:55", Fabricant: "Cisco", Nom: "sw1", Ports: []int{22, 443}, Banniere: "SSH-2.0-Cisco-1.25"}}}}
	var rf OutilFin
	contient(t, allerRetour(t, TOutilFin, f, &rf), `"id":"o-2"`, `"type":"scan"`, `"debut":1796227200`, `"fin":1796227260`,
		`"hotes":[{"ip":"192.0.2.2","mac":"00:11:22:33:44:55","fabricant":"Cisco","nom":"sw1","ports":[22,443],"banniere":"SSH-2.0-Cisco-1.25"}]`)
	if !reflect.DeepEqual(rf, f) {
		t.Fatalf("relu %+v", rf)
	}
	b, _ := json.Marshal(OutilFin{ID: "o-3", Erreur: "cible hors des réseaux du boîtier"})
	contient(t, string(b), `"erreur":"cible hors des réseaux du boîtier"`)
	for _, absent := range []string{"resultat", "capture"} {
		if strings.Contains(string(b), absent) {
			t.Fatalf("%s sérialisé dans un refus : %s", absent, b)
		}
	}
	b, _ = json.Marshal(OutilFin{ID: "o-4", Capture: true, Resultat: &ResultatOutil{Type: OutilCapture}})
	contient(t, string(b), `"capture":true`)
	if TailleMaxCapture != 200<<20 || EnteteSHA256 != "X-Relais-SHA256" {
		t.Fatal("constantes du dépôt des captures")
	}
}

// TestBonjourArch: the architecture of the agent package travels in
// bonjour; absent from an old agent.
func TestBonjourArch(t *testing.T) {
	j, err := json.Marshal(Bonjour{VersionProto: VersionProto, VersionAgent: "0.5.1", Arch: "armhf"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(j), `"arch":"armhf"`) {
		t.Errorf("bonjour = %s", j)
	}
	var b Bonjour
	if err := json.Unmarshal([]byte(`{"version_proto":1,"version_agent":"0.4.0","nom_hote":"relais-01","etat":{}}`), &b); err != nil || b.Arch != "" {
		t.Errorf("bonjour ancien : %+v, %v", b, err)
	}
}

// TestJalon6AllerRetour: structured lines, reported TFTP drops and
// prepared operations (milestone 6).
func TestJalon6AllerRetour(t *testing.T) {
	d := ExecutionDonnees{ID: "h-0a1b", Partie: 2, Derniere: true, Ignorees: 3, Lignes: []lignes.Ligne{
		{Type: lignes.TypeEquipement, Champs: map[string]string{"serie": "FOC1234X567", "modele": "WS-C2960X-24PS-L"}},
		{Type: lignes.TypeVLAN, Champs: map[string]string{"id": "10", "nom": "Voix"}},
	}}
	var rd ExecutionDonnees
	contient(t, allerRetour(t, TExecutionDonnees, d, &rd), `"id":"h-0a1b"`, `"partie":2`, `"derniere":true`,
		`"ignorees":3`, `"lignes":[{"type":"equipement","champs":{"modele":"WS-C2960X-24PS-L","serie":"FOC1234X567"}}`)
	if !reflect.DeepEqual(rd, d) {
		t.Fatalf("relu %+v", rd)
	}

	f := FichierDepose{Nom: "sw-etage2-confg", Taille: 4321, SHA256: "ab12", Origine: "192.0.2.12", Quand: 1796227200}
	var rf FichierDepose
	contient(t, allerRetour(t, TFichierDepose, f, &rf), `"nom":"sw-etage2-confg"`, `"taille":4321`, `"sha256":"ab12"`, `"origine":"192.0.2.12"`, `"quand":1796227200`)
	if rf != f {
		t.Fatalf("relu %+v", rf)
	}

	o := Operation{ID: 42, Titre: "Mise à jour de sw-accueil", Script: ScriptPublie{Slug: "mise-a-jour-ios", Version: "1.0.0", Public: "client"},
		Params: map[string]string{"image": "c2960x-universalk9-mz.152-7.E9.bin", "liberer_flash": "true"}, Connexion: "console:console1",
		Fichiers: []FichierPreparer{{ID: 7, Nom: "c2960x-universalk9-mz.152-7.E9.bin", Taille: 26476544, MD5: "cd34", Jusqua: 1796832000}},
		Jusqua:   1796832000, Etapes: []string{"Équipement détecté", "Image compatible"}}
	var ro Operation
	brut := allerRetour(t, TOperation, o, &ro)
	contient(t, brut, `"id":42`, `"titre":"Mise à jour de sw-accueil"`, `"script":{"slug":"mise-a-jour-ios"`, `"connexion":"console:console1"`,
		`"fichiers":[{"id":7`, `"jusqua":1796832000`, `"etapes":["Équipement détecté","Image compatible"]`)
	if strings.Contains(brut, "secret") {
		t.Fatalf("operation porte un champ secret : %s", brut)
	}
	if !reflect.DeepEqual(ro, o) {
		t.Fatalf("relu %+v", ro)
	}
	var ra OperationAnnuler
	contient(t, allerRetour(t, TOperationAnnuler, OperationAnnuler{ID: 42}, &ra), `"id":42`)
	var rdem OperationDemarrer
	contient(t, allerRetour(t, TOperationDemarrer, OperationDemarrer{ID: 42}, &rdem), `"id":42`)

	if OrigineClient != "client" || ParamOrigineDepot != "origine" || OrigineDepotTFTP != "tftp" || EnteteTypeDepot != "X-Relais-Type" {
		t.Fatal("constantes des dépôts du jalon 6")
	}
	for _, ty := range []string{TypeDepotRunning, TypeDepotStartup, TypeDepotAutre} {
		if !TypeDepotValide(ty) {
			t.Errorf("type de dépôt %q refusé", ty)
		}
	}
	if TypeDepotValide("") || TypeDepotValide("RUNNING") {
		t.Error("type de dépôt invalide accepté")
	}
}
