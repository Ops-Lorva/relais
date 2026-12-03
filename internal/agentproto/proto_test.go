package agentproto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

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

// allerRetour sérialise v dans un message de type ty, le relit dans
// relu et rend le JSON des données.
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
