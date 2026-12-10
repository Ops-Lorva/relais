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

// TestLireReseauSansTunnels: the tunnels' addresses (relais0, wg*, tun*,
// tap*) are not those of the client network.
func TestLireReseauSansTunnels(t *testing.T) {
	sansVoisin(t)
	adresse := func(a byte) []net.Addr {
		return []net.Addr{&net.IPNet{IP: net.IPv4(10, 99, 0, a), Mask: net.CIDRMask(32, 32)}}
	}
	ifaces := func() ([]Interface, error) {
		return []Interface{
			{Nom: "eth0", Flags: net.FlagUp, Adresses: []net.Addr{&net.IPNet{IP: net.IPv4(192, 0, 2, 3), Mask: net.CIDRMask(24, 32)}}},
			{Nom: "relais0", Flags: net.FlagUp, Adresses: adresse(1)},
			{Nom: "wg0", Flags: net.FlagUp, Adresses: adresse(2)},
			{Nom: "tun0", Flags: net.FlagUp, Adresses: adresse(3)},
			{Nom: "tap1", Flags: net.FlagUp, Adresses: adresse(4)},
		}, nil
	}
	r := LireReseau(t.TempDir(), ifaces, func() (string, error) { return "", nil })
	if !reflect.DeepEqual(r.Adresses, []string{"192.0.2.3/24"}) {
		t.Fatalf("adresses %v", r.Adresses)
	}
}

// TestLireReseauSansWifiDeGestion: the management access point (shared
// wlan0, 10.42.0.1) and its relais-wifi connection are not the client's
// network.
func TestLireReseauSansWifiDeGestion(t *testing.T) {
	sansVoisin(t)
	ifaces := func() ([]Interface, error) {
		return []Interface{
			{Nom: "wlan0", Flags: net.FlagUp | net.FlagRunning, Adresses: []net.Addr{&net.IPNet{IP: net.IPv4(10, 42, 0, 1), Mask: net.CIDRMask(24, 32)}}},
		}, nil
	}
	r := LireReseau(t.TempDir(), ifaces, func() (string, error) { return "relais-wifi\n", nil })
	if len(r.Adresses) != 0 || r.Profil != "" {
		t.Fatalf("adresses %v profil %q", r.Adresses, r.Profil)
	}
	r = LireReseau(t.TempDir(), ifaces, func() (string, error) { return "relais-wifi\nrelais-site-eth0\n", nil })
	if r.Profil != "relais-site-eth0" {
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

// sansVoisin replaces the listening on eth0 for the duration of the test.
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

// TestLireReseauInterfaces: etat.reseau.interfaces lists the interfaces
// except loopback, with their type (read under sys/class/net), their
// state and all their addresses.
func TestLireReseauInterfaces(t *testing.T) {
	sansVoisin(t)
	racine := t.TempDir()
	for chemin, contenu := range map[string]string{
		"sys/class/net/eth0/type":      "1\n",
		"sys/class/net/eth0/uevent":    "INTERFACE=eth0\nIFINDEX=2\n",
		"sys/class/net/eth1/type":      "1\n",
		"sys/class/net/eth0.20/type":   "1\n",
		"sys/class/net/eth0.20/uevent": "DEVTYPE=vlan\nINTERFACE=eth0.20\n",
		"sys/class/net/wlan0/type":     "1\n",
		"sys/class/net/wlan0/uevent":   "DEVTYPE=wlan\nINTERFACE=wlan0\n",
		"sys/class/net/relais0/type":   "65534\n",
		"sys/class/net/relais0/uevent": "DEVTYPE=wireguard\nINTERFACE=relais0\n",
		"sys/class/net/docker0/type":   "1\n",
		"sys/class/net/docker0/uevent": "DEVTYPE=bridge\n",
		"sys/class/net/tun0/type":      "65534\n",
	} {
		p := filepath.Join(racine, chemin)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contenu), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ifaces := func() ([]Interface, error) {
		return []Interface{
			{Nom: "lo", Flags: net.FlagUp | net.FlagLoopback | net.FlagRunning},
			{Nom: "eth0", Flags: net.FlagUp | net.FlagRunning, Adresses: []net.Addr{
				&net.IPNet{IP: net.IPv4(192, 0, 2, 3), Mask: net.CIDRMask(24, 32)},
				&net.IPNet{IP: net.ParseIP("2001:db8::3"), Mask: net.CIDRMask(64, 128)},
			}},
			{Nom: "eth1", Flags: net.FlagUp},
			{Nom: "eth0.20", Flags: 0},
			{Nom: "wlan0", Flags: net.FlagUp | net.FlagRunning},
			{Nom: "relais0", Flags: net.FlagUp | net.FlagRunning},
			{Nom: "docker0", Flags: net.FlagUp},
			{Nom: "tun0", Flags: net.FlagUp | net.FlagRunning},
		}, nil
	}
	r := LireReseau(racine, ifaces, func() (string, error) { return "", nil })
	veut := []agentproto.InterfaceReseau{
		{Nom: "eth0", Type: "ethernet", Etat: "up", Adresses: []string{"192.0.2.3/24", "2001:db8::3/64"}},
		{Nom: "eth1", Type: "ethernet", Etat: "down"},
		{Nom: "eth0.20", Type: "vlan", Etat: "down"},
		{Nom: "wlan0", Type: "wifi", Etat: "up"},
		{Nom: "relais0", Type: "wireguard", Etat: "up"},
		{Nom: "docker0", Type: "bridge", Etat: "down"},
		{Nom: "tun0", Type: "autre", Etat: "up"},
	}
	if !reflect.DeepEqual(r.Interfaces, veut) {
		t.Fatalf("interfaces :\n%+v\nveut\n%+v", r.Interfaces, veut)
	}
}
