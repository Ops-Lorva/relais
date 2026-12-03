package agent

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestLireReseau(t *testing.T) {
	racine := t.TempDir()
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth0\t000200C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n" +
		"eth0\t00000000\t010200C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	if err := os.MkdirAll(filepath.Join(racine, "proc/net"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(racine, "proc/net/route"), []byte(route), 0o644); err != nil {
		t.Fatal(err)
	}
	ifaces := func() ([]Interface, error) {
		return []Interface{
			{Nom: "lo", Flags: net.FlagUp | net.FlagLoopback, Adresses: []net.Addr{&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}}},
			{Nom: "eth0", Flags: net.FlagUp, Adresses: []net.Addr{
				&net.IPNet{IP: net.IPv4(192, 0, 2, 3), Mask: net.CIDRMask(24, 32)},
				&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
			}},
			{Nom: "wlan0", Flags: 0, Adresses: []net.Addr{&net.IPNet{IP: net.IPv4(198, 51, 100, 1), Mask: net.CIDRMask(24, 32)}}},
		}, nil
	}
	nmcli := func() (string, error) { return "", errors.New("nmcli absent") }
	sansVoisin(t)

	r := LireReseau(racine, ifaces, nmcli)
	if r.Passerelle != "192.0.2.1" {
		t.Fatalf("passerelle %q", r.Passerelle)
	}
	if !reflect.DeepEqual(r.Adresses, []string{"192.0.2.3/24"}) {
		t.Fatalf("adresses %v", r.Adresses)
	}
	if r.Profil != "" || r.Voisin != nil {
		t.Fatalf("profil %q voisin %v", r.Profil, r.Voisin)
	}

	r = LireReseau(racine, ifaces, func() (string, error) { return "Clinique Nord\nWifi-gestion\n", nil })
	if r.Profil != "Clinique Nord" {
		t.Fatalf("profil %q", r.Profil)
	}
}

func TestLireReseauSansRoute(t *testing.T) {
	sansVoisin(t)
	r := LireReseau(t.TempDir(), func() ([]Interface, error) { return nil, errors.New("pas d'interfaces") }, func() (string, error) { return "", nil })
	if r.Passerelle != "" || r.Adresses == nil || len(r.Adresses) != 0 {
		t.Fatalf("%+v", r)
	}
}

// sansVoisin remplace l'écoute d'eth0 le temps du test.
func sansVoisin(t *testing.T) {
	t.Helper()
	avant := voisins
	voisins = func() []agentproto.Voisin { return nil }
	t.Cleanup(func() { voisins = avant })
}

func TestLireReseauVoisins(t *testing.T) {
	avant := voisins
	t.Cleanup(func() { voisins = avant })
	vus := []agentproto.Voisin{
		{Nom: "sw-coeur.example", Port: "GigabitEthernet0/24", Protocole: "cdp"},
		{Nom: "sw-coeur.example", Port: "Gi0/24", Protocole: "lldp"},
	}
	voisins = func() []agentproto.Voisin { return vus }
	r := LireReseau(t.TempDir(), func() ([]Interface, error) { return nil, nil }, func() (string, error) { return "", nil })
	if !reflect.DeepEqual(r.Voisins, vus) || r.Voisin == nil || *r.Voisin != vus[0] {
		t.Fatalf("%+v", r)
	}
}
