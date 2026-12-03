package lldp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func trame(t testing.TB, nom string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", nom))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLLDPCisco(t *testing.T) {
	a, err := Lire(trame(t, "lldp-cisco.bin"))
	if err != nil {
		t.Fatal(err)
	}
	attendu := agentproto.Voisin{
		Nom: "sw-atelier.example", Port: "Gi1/0/12", Protocole: "lldp", Adresse: "192.0.2.2",
		Modele:    "Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.2(7)E8, RELEASE SOFTWARE (fc1)",
		Capacites: "bridge",
	}
	if a.Voisin != attendu || a.Duree != 120*time.Second || a.Cle != "lldp 00:1b:54:aa:bb:00 Gi1/0/12" {
		t.Fatalf("%+v", a)
	}
}

func TestLLDPAutreMarque(t *testing.T) {
	a, err := Lire(trame(t, "lldp-aruba.bin"))
	if err != nil {
		t.Fatal(err)
	}
	attendu := agentproto.Voisin{
		Nom: "Aruba-2930F-bureau", Port: "12", Protocole: "lldp", Adresse: "198.51.100.4",
		Modele:    "Aruba JL259A 2930F-24G-4SFP Switch, revision WC.16.10.0012, ROM WC.17.02.0006",
		Capacites: "bridge,router",
	}
	if a.Voisin != attendu || a.Duree != 120*time.Second {
		t.Fatalf("%+v", a)
	}
}

func TestLLDPPortMAC(t *testing.T) {
	// Identifiant de port en adresse MAC : la description est plus parlante.
	b := []byte{0x01, 0x80, 0xc2, 0, 0, 0x0e, 2, 0, 0, 0, 0, 1, 0x88, 0xcc}
	b = append(b, 0x02, 0x07, 4, 2, 0, 0, 0, 0, 9) // châssis MAC
	b = append(b, 0x04, 0x07, 3, 2, 0, 0, 0, 0, 1) // port MAC
	b = append(b, 0x06, 0x02, 0, 30)               // TTL
	b = append(b, 0x08, 0x07)
	b = append(b, "Port 12"...)
	b = append(b, 0, 0)
	a, err := Lire(b)
	if err != nil {
		t.Fatal(err)
	}
	if a.Voisin.Port != "Port 12" || a.Voisin.Nom != "02:00:00:00:00:09" || a.Duree != 30*time.Second {
		t.Fatalf("%+v", a)
	}
}

func TestTrameTronquee(t *testing.T) {
	for _, nom := range []string{"lldp-cisco.bin", "lldp-aruba.bin", "cdp-v2.bin"} {
		b := trame(t, nom)
		for i := range b {
			Lire(b[:i]) // ni panique ni lecture hors limites
		}
		// Longueurs de TLV gonflées.
		for i := 14; i < len(b); i++ {
			c := append([]byte(nil), b...)
			c[i] = 0xff
			Lire(c)
		}
	}
	if _, err := Lire(nil); err == nil {
		t.Fatal("trame vide acceptée")
	}
	if _, err := Lire(trame(t, "lldp-cisco.bin")[:20]); err == nil {
		t.Fatal("trame sans TTL acceptée")
	}
}

func FuzzLLDP(f *testing.F) {
	for _, nom := range []string{"lldp-cisco.bin", "lldp-aruba.bin", "cdp-v2.bin"} {
		f.Add(trame(f, nom))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := Lire(b)
		if err == nil && (a.Voisin.Protocole == "" || a.Duree < 0) {
			t.Fatalf("%+v", a)
		}
	})
}

func TestExpiration(t *testing.T) {
	e := NouvelleEcoute()
	t0 := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	maintenant := t0
	e.maintenant = func() time.Time { return maintenant }
	e.Recevoir(trame(t, "lldp-cisco.bin")) // 120 s
	e.Recevoir(trame(t, "cdp-v2.bin"))     // 180 s
	e.Recevoir([]byte("pas une trame"))
	if v := e.Voisins(); len(v) != 2 || v[0].Protocole != "cdp" || v[1].Protocole != "lldp" || v[0].Vu != t0.Unix() {
		t.Fatalf("%+v", v)
	}
	maintenant = t0.Add(121 * time.Second)
	if v := e.Voisins(); len(v) != 1 || v[0].Protocole != "cdp" {
		t.Fatalf("LLDP non expiré : %+v", v)
	}
	// Une nouvelle annonce prolonge.
	e.Recevoir(trame(t, "cdp-v2.bin"))
	maintenant = t0.Add(300 * time.Second)
	if v := e.Voisins(); len(v) != 1 || v[0].Vu != t0.Add(121*time.Second).Unix() {
		t.Fatalf("%+v", v)
	}
	maintenant = t0.Add(302 * time.Second)
	if v := e.Voisins(); len(v) != 0 {
		t.Fatalf("CDP non expiré : %+v", v)
	}
	// TTL 0 : le voisin s'en va tout de suite.
	e.Recevoir(trame(t, "lldp-cisco.bin"))
	b := trame(t, "lldp-cisco.bin")
	ttl := 14 + 2 + 7 + 2 + 9 + 2 // en-tête, châssis, port, puis valeur du TTL
	b[ttl], b[ttl+1] = 0, 0
	e.Recevoir(b)
	if v := e.Voisins(); len(v) != 0 {
		t.Fatalf("TTL 0 ignoré : %+v", v)
	}
}

func TestFiltreBPF(t *testing.T) {
	// Le filtre noyau ne laisse passer que LLDP et CDP.
	for nom, attendu := range map[string]bool{"lldp-cisco.bin": true, "cdp-v2.bin": true} {
		if executerFiltre(trame(t, nom)) != attendu {
			t.Fatalf("%s", nom)
		}
	}
	ipv4 := append([]byte{0, 0x11, 0x22, 0x33, 0x44, 0x55, 2, 0, 0, 0, 0, 1, 0x08, 0x00}, make([]byte, 40)...)
	stp := append([]byte{0x01, 0x80, 0xc2, 0, 0, 0, 2, 0, 0, 0, 0, 1, 0, 0x26, 0x42, 0x42, 3}, make([]byte, 38)...)
	pvst := append([]byte{0x01, 0x00, 0x0c, 0xcc, 0xcc, 0xcd, 2, 0, 0, 0, 0, 1, 0, 0x32}, make([]byte, 50)...)
	for _, b := range [][]byte{ipv4, stp, pvst} {
		if executerFiltre(b) {
			t.Fatalf("% x accepté", b[:14])
		}
	}
}

// executerFiltre joue le filtre BPF de l'écoute sur une trame : seules
// les instructions qu'il emploie sont connues.
func executerFiltre(b []byte) bool {
	var a uint32
	for pc := 0; pc < len(filtre); pc++ {
		i := filtre[pc]
		switch i.Code {
		case 0x28: // ldh [k]
			if int(i.K)+2 > len(b) {
				return false
			}
			a = uint32(b[i.K])<<8 | uint32(b[i.K+1])
		case 0x20: // ld [k]
			if int(i.K)+4 > len(b) {
				return false
			}
			a = uint32(b[i.K])<<24 | uint32(b[i.K+1])<<16 | uint32(b[i.K+2])<<8 | uint32(b[i.K+3])
		case 0x15: // jeq #k
			if a == i.K {
				pc += int(i.Jt)
			} else {
				pc += int(i.Jf)
			}
		case 0x06: // ret #k
			return i.K != 0
		default:
			panic("instruction inconnue")
		}
	}
	return false
}
