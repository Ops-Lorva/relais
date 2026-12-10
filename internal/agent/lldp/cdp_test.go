package lldp

import (
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestCDPv2(t *testing.T) {
	a, err := Lire(trame(t, "cdp-v2.bin"))
	if err != nil {
		t.Fatal(err)
	}
	attendu := agentproto.Voisin{
		Nom: "sw-coeur.example", Port: "GigabitEthernet0/24", Protocole: "cdp",
		Adresse: "203.0.113.1", Modele: "cisco WS-C2960X-48FPD-L", Capacites: "switch,igmp",
	}
	if a.Voisin != attendu || a.Duree != 180*time.Second || a.Cle != "cdp sw-coeur.example GigabitEthernet0/24" {
		t.Fatalf("%+v", a)
	}
}

func TestCDPAdresseSansGestion(t *testing.T) {
	// Without a management address TLV, the interface's address is used.
	b := trame(t, "cdp-v2.bin")
	i := len(b) - (4 + 13)
	if b[i] != 0x00 || b[i+1] != 0x16 {
		t.Fatalf("TLV attendu en fin : % x", b[i:])
	}
	a, err := Lire(b[:i])
	if err != nil || a.Voisin.Adresse != "192.0.2.1" {
		t.Fatalf("%+v %v", a, err)
	}
}
