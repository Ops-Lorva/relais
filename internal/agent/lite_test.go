package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestInstallationMode: install-lite.sh writes "mode": "lite"; the full
// install.sh writes no mode.
func TestInstallationMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "installation.json")
	os.WriteFile(path, []byte(`{"mode": "lite"}`+"\n"), 0o640)
	inst, err := LireInstallation(path)
	if err != nil || inst.Mode != agentproto.ModeLite || !inst.Lite() {
		t.Fatalf("%+v %v", inst, err)
	}
	os.WriteFile(path, []byte(`{"fuseau": "Europe/Paris"}`), 0o640)
	inst, err = LireInstallation(path)
	if err != nil || inst.Mode != "" || inst.Lite() {
		t.Fatalf("%+v %v", inst, err)
	}
}

// liteProvider returns a lite provider on a root where dev/ttyUSB0 is a
// real terminal: a full provider would list it.
func liteProvider(t *testing.T) (*Fournisseur, string) {
	t.Helper()
	_, slave := ouvrirPTY(t)
	root := t.TempDir()
	arbo(t, root, map[string]string{"dev/ttyUSB0": slave})
	state := t.TempDir()
	f := NouveauFournisseur(Config{Racine: root, DossierEtat: state, Lite: true,
		Capabilities: []string{agentproto.CapShell, agentproto.CapTCP}}, &agentclient.EtatLocal{BoitierID: 4})
	f.listInterfaces = func() ([]Interface, error) { return nil, nil }
	f.activeProfile = func() (string, error) { return "", errors.New("no nmcli in lite") }
	return f, state
}

// TestLiteNoSerialPorts: in lite, serial ports are never enumerated nor
// probed, and no port ID is written to agent.json.
func TestLiteNoSerialPorts(t *testing.T) {
	sansVoisin(t)
	f, state := liteProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { f.Surveiller(ctx, make(chan struct{}, 1)); close(done) }()
	<-done
	if e := f.Etat(); len(e.Ports) != 0 {
		t.Fatalf("ports %+v", e.Ports)
	}
	if _, err := os.Lstat(filepath.Join(state, "agent.json")); !os.IsNotExist(err) {
		t.Fatalf("agent.json: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state, "vitesses.json")); !os.IsNotExist(err) {
		t.Fatalf("vitesses.json: %v", err)
	}
}

// TestLiteBonjour: a lite agent announces its mode and capabilities; a
// full agent announces neither.
func TestLiteBonjour(t *testing.T) {
	sansVoisin(t)
	f, _ := liteProvider(t)
	b := f.Bonjour("unifi")
	if b.Mode != agentproto.ModeLite || !slices.Equal(b.Capabilities, []string{agentproto.CapShell, agentproto.CapTCP}) || len(b.Etat.Ports) != 0 {
		t.Fatalf("%+v", b)
	}
	full := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{})
	if b := full.Bonjour("relais-04"); b.Mode != "" || b.Capabilities != nil {
		t.Fatalf("%+v", b)
	}
}

// TestLiteStreams: in lite, console and the SSH jump to the host's sshd
// are refused without dialling anything; a device's private address is
// still relayed.
func TestLiteStreams(t *testing.T) {
	sansVoisin(t)
	echo := ecouteEcho(t)
	f, dialer := fournisseurTCP(t, echo, "192.168.1.2/32")
	f.cfg.Lite = true
	for _, o := range []agentproto.OuvrirFlux{
		{Canal: 1, Type: agentproto.TypeConsole, Port: "console1"},
		{Canal: 2, Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH},
	} {
		if _, err := f.Ouvrir(context.Background(), o); !errors.Is(err, agentproto.ErrLiteRefused) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	// The tcp stream refuses the jump by itself too.
	if _, err := f.ouvrirTCP(context.Background(), agentproto.OuvrirFlux{Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH}); !errors.Is(err, agentproto.ErrLiteRefused) {
		t.Errorf("ouvrirTCP: %v", err)
	}
	if len(dialer.composees) != 0 {
		t.Fatalf("dialled %v", dialer.composees)
	}
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 4, Type: agentproto.TypeTCP, Cible: "192.168.1.10:22"})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	fl.Write([]byte("SSH-2"))
	if got, err := io.ReadAll(fl); err != nil || string(got) != "SSH-2" {
		t.Fatalf("%q %v", got, err)
	}
}

// TestLiteHostAddresses: in lite, a tcp stream may reach the host's own
// LAN addresses, any port (the service it carries, a controller's web UI);
// never loopback nor an address within the networks of the tunnels, even
// one of the host's. The same addresses stay refused to a full box.
func TestLiteHostAddresses(t *testing.T) {
	echo := ecouteEcho(t)
	f, dialer := fournisseurTCP(t, echo, "192.168.1.2/32", "fd00:1::2/128", "10.99.0.2/32", "10.99.0.0/24")
	f.etat.Tunnel = &agentproto.Tunnel{IP: "10.200.0.7", Reseau: "10.200.0.0/24"}
	// 10.99.0.2 and 10.200.0.7 are listed as LAN addresses here only to
	// check that the tunnels' networks win.
	f.adressesLAN = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.168.1.2"), netip.MustParseAddr("fd00:1::2"),
			netip.MustParseAddr("10.99.0.2"), netip.MustParseAddr("10.200.0.7"), netip.MustParseAddr("127.0.0.1")}
	}
	// Loopback is already refused by agentproto.LiteStreamAllowed.
	refused := func(err error) bool {
		return errors.Is(err, ErrCibleRefusee) || errors.Is(err, agentproto.ErrLiteRefused)
	}
	open := func(cible string) error {
		fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 5, Type: agentproto.TypeTCP, Cible: cible})
		if err == nil {
			fl.Close()
		}
		return err
	}

	f.cfg.Lite = true
	for _, cible := range []string{"192.168.1.2:8443", "192.168.1.2:22", "[fd00:1::2]:443"} {
		if err := open(cible); err != nil {
			t.Errorf("lite, own address %s: %v", cible, err)
		}
	}
	if !slices.Equal(dialer.composees, []string{"192.168.1.2:8443", "192.168.1.2:22", "[fd00:1::2]:443"}) {
		t.Errorf("dialled %v", dialer.composees)
	}
	for _, cible := range []string{"127.0.0.1:8443", "[::1]:443", "10.99.0.2:22", "10.99.0.9:22", "10.200.0.7:22", "10.200.0.1:443"} {
		if err := open(cible); !refused(err) {
			t.Errorf("lite, %s: %v", cible, err)
		}
	}
	if err := open(agentproto.CibleSSH); !errors.Is(err, agentproto.ErrLiteRefused) {
		t.Errorf("lite, jump: %v", err)
	}

	f.cfg.Lite = false
	dialer.composees = nil
	for _, cible := range []string{"192.168.1.2:8443", "[fd00:1::2]:443", "127.0.0.1:8443", "10.99.0.2:22", "10.200.0.7:22"} {
		if err := open(cible); !errors.Is(err, ErrCibleRefusee) {
			t.Errorf("full, %s: %v", cible, err)
		}
	}
	if len(dialer.composees) != 0 {
		t.Errorf("full: dialled %v", dialer.composees)
	}
}

// TestAdressesLAN: the host's LAN addresses leave out loopback.
func TestAdressesLAN(t *testing.T) {
	for _, a := range adressesLAN() {
		if a.IsLoopback() {
			t.Fatalf("loopback %s in %v", a, adressesLAN())
		}
	}
}

// TestLiteNetworkState: in lite, nmcli is never run and the host's
// virtual interfaces (containers, VMs) are neither listed nor counted as
// the site's addresses.
func TestLiteNetworkState(t *testing.T) {
	sansVoisin(t)
	f, _ := liteProvider(t)
	addr := func(a, b, c, d byte, bits int) []net.Addr {
		return []net.Addr{&net.IPNet{IP: net.IPv4(a, b, c, d), Mask: net.CIDRMask(bits, 32)}}
	}
	f.listInterfaces = func() ([]Interface, error) {
		return []Interface{
			{Nom: "lo", Flags: net.FlagUp | net.FlagLoopback, Adresses: addr(127, 0, 0, 1, 8)},
			{Nom: "ens18", Flags: net.FlagUp | net.FlagRunning, Adresses: addr(192, 168, 1, 5, 24)},
			{Nom: "docker0", Flags: net.FlagUp | net.FlagRunning, Adresses: addr(172, 17, 0, 1, 16)},
			{Nom: "br-1a2b3c", Flags: net.FlagUp | net.FlagRunning, Adresses: addr(172, 18, 0, 1, 16)},
			{Nom: "veth12ab", Flags: net.FlagUp | net.FlagRunning},
			{Nom: "virbr0", Flags: net.FlagUp | net.FlagRunning, Adresses: addr(192, 168, 122, 1, 24)},
		}, nil
	}
	called := false
	f.activeProfile = func() (string, error) { called = true; return "", nil }
	r := f.Etat().Reseau
	if called {
		t.Fatal("nmcli run in lite")
	}
	var names []string
	for _, i := range r.Interfaces {
		names = append(names, i.Nom)
	}
	if !slices.Equal(names, []string{"ens18"}) || !reflect.DeepEqual(r.Adresses, []string{"192.168.1.5/24"}) {
		t.Fatalf("interfaces %v addresses %v", names, r.Adresses)
	}
}

func TestVirtualInterface(t *testing.T) {
	for _, name := range []string{"docker0", "br-1a2b3c", "veth12ab", "virbr0", "cni0", "podman0", "lxcbr0", "vnet3"} {
		if !VirtualInterface(name) {
			t.Errorf("%s not virtual", name)
		}
	}
	for _, name := range []string{"eth0", "ens18", "enp3s0", "br0", "bond0", "eth0.20", "wlan0"} {
		if VirtualInterface(name) {
			t.Errorf("%s virtual", name)
		}
	}
}

// TestDefaultRouteInterface: the interface of the default route with the
// lowest metric; none without a default route.
func TestDefaultRouteInterface(t *testing.T) {
	root := t.TempDir()
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"ens19\t00000000\t0101A8C0\t0003\t0\t0\t200\t00000000\t0\t0\t0\n" +
		"ens18\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	arboFichier(t, filepath.Join(root, "proc/net/route"), route)
	if got := DefaultRouteInterface(root); got != "ens18" {
		t.Fatalf("%q", got)
	}
	if got := DefaultRouteInterface(t.TempDir()); got != "" {
		t.Fatalf("without routes: %q", got)
	}
}

// TestNeighboursOnDefaultRoute: in lite, CDP and LLDP are listened to on
// the default route's interface instead of eth0; without a default route,
// eth0.
func TestNeighboursOnDefaultRoute(t *testing.T) {
	before := neighboursInterface
	t.Cleanup(func() { neighboursInterface = before })
	if got := neighboursInterface(); got != InterfaceVoisins {
		t.Fatalf("default %q", got)
	}
	root := t.TempDir()
	NeighboursOnDefaultRoute(root)
	if got := neighboursInterface(); got != InterfaceVoisins {
		t.Fatalf("without routes %q", got)
	}
	arboFichier(t, filepath.Join(root, "proc/net/route"), "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\n"+
		"ens18\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\n")
	if got := neighboursInterface(); got != "ens18" {
		t.Fatalf("%q", got)
	}
}

// TestLiteCapabilities: shell and web only with their socket, tcp and dns
// always, the other tools only if their program is installed.
func TestLiteCapabilities(t *testing.T) {
	look := func(name string) (string, error) {
		if name == "ping" || name == "nmap" {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	got := LiteCapabilities(Config{SocketShell: "/run/relais-shell/shell.sock"}, look)
	want := []string{agentproto.CapShell, agentproto.CapTCP, agentproto.CapToolPing, agentproto.CapToolDNS, agentproto.CapToolScan}
	if !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	all := func(name string) (string, error) { return "/usr/bin/" + name, nil }
	got = LiteCapabilities(Config{SocketShell: "s", SocketWeb: "w"}, all)
	want = []string{agentproto.CapShell, agentproto.CapTCP, agentproto.CapWeb, agentproto.CapToolPing,
		agentproto.CapToolTraceroute, agentproto.CapToolDNS, agentproto.CapToolScan, agentproto.CapToolCapture}
	if !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func arboFichier(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
