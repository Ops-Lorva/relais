package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestCibleTCPRefusee: towards loopback, only 127.0.0.1:22 is allowed;
// the rest is refused ("cible refusée"), without attempting a connection.
func TestCibleTCPRefusee(t *testing.T) {
	ecoute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ecoute.Close()
	f := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{})
	f.cibleTCP = ecoute.Addr().String()
	for _, cible := range []string{"", ecoute.Addr().String(), "127.0.0.1:2222", "localhost:22", "[::1]:22",
		"127.0.0.1:22 ", "127.0.0.1", "127.0.0.01:22", "0x7f000001:22"} {
		_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: cible})
		if !errors.Is(err, ErrCibleRefusee) || err.Error() != "cible refusée" {
			t.Fatalf("cible %q : %v", cible, err)
		}
	}
}

// TestTCPRelaie: bytes go through in both directions; the end of the
// connection returns EOF ("fin du flux"); nothing listening → "connexion
// refusée".
func TestTCPRelaie(t *testing.T) {
	ecoute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ecoute.Close()
	go func() {
		c, err := ecoute.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 5)
		io.ReadFull(c, buf)
		c.Write(buf)
		c.Close()
	}()
	f := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{})
	f.cibleTCP = ecoute.Addr().String()
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	if _, err := fl.Write([]byte("SSH-2")); err != nil {
		t.Fatal(err)
	}
	if err := fl.Taille(80, 24); err != nil {
		t.Fatal(err)
	}
	if err := fl.Break(); err != nil {
		t.Fatal(err)
	}
	recu, err := io.ReadAll(fl)
	if err != nil || string(recu) != "SSH-2" {
		t.Fatalf("reçu %q, %v", recu, err)
	}

	ecoute.Close()
	_, err = f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 10, Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH})
	if !errors.Is(err, ErrConnexionRefusee) || err.Error() != "connexion refusée" {
		t.Fatalf("rien n'écoute : %v", err)
	}
}

// fauxComposeur connects any requested address to the test listener and
// records the addresses dialled.
type fauxComposeur struct {
	vers      string
	composees []string
}

func (c *fauxComposeur) composer(ctx context.Context, adresse string) (net.Conn, error) {
	c.composees = append(c.composees, adresse)
	var d net.Dialer
	return d.DialContext(ctx, "tcp", c.vers)
}

// ecouteEcho returns a listener that sends back the first 5 bytes
// received then closes, one connection after the other.
func ecouteEcho(t *testing.T) net.Listener {
	t.Helper()
	ecoute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ecoute.Close() })
	go func() {
		for {
			c, err := ecoute.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 5)
			io.ReadFull(c, buf)
			c.Write(buf)
			c.Close()
		}
	}()
	return ecoute
}

// fournisseurTCP returns a provider whose tcp streams end at the
// listener, with the tunnel 100.64.0.0/24 and the given box addresses.
func fournisseurTCP(t *testing.T, ecoute net.Listener, boitier ...string) (*Fournisseur, *fauxComposeur) {
	t.Helper()
	f := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{
		Tunnel: &agentproto.Tunnel{IP: "100.64.0.7", Reseau: "100.64.0.0/24"},
	})
	f.cibleTCP = ecoute.Addr().String()
	c := &fauxComposeur{vers: ecoute.Addr().String()}
	f.composerTCP = c.composer
	f.reseauxBoitier = func() []netip.Prefix {
		var r []netip.Prefix
		for _, p := range boitier {
			r = append(r, netip.MustParsePrefix(p))
		}
		return r
	}
	return f, c
}

// TestTCPAdresseEquipement: since agent 0.7.0, a tcp stream reaches the
// private address of a device (IPv4 RFC 1918 or IPv6 ULA, port 22 or
// other), as is, and relays its bytes.
func TestTCPAdresseEquipement(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, c := fournisseurTCP(t, ecoute, "192.168.1.2/32", "10.99.0.0/24")
	for i, cible := range []string{"192.168.1.10:22", "172.16.4.21:2222", "10.0.0.5:22", "[fd12:3456::10]:22"} {
		fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: uint32(20 + i), Type: agentproto.TypeTCP, Cible: cible})
		if err != nil {
			t.Fatalf("%s : %v", cible, err)
		}
		if _, err := fl.Write([]byte("SSH-2")); err != nil {
			t.Fatal(err)
		}
		recu, err := io.ReadAll(fl)
		fl.Close()
		if err != nil || string(recu) != "SSH-2" {
			t.Fatalf("%s : reçu %q, %v", cible, recu, err)
		}
		if c.composees[i] != cible {
			t.Fatalf("composé %q pour %q", c.composees[i], cible)
		}
	}
}

// TestTCPRefuseBoucleEtTunnel: neither loopback (other than CibleSSH),
// nor an address of the box, nor the network of the tunnel to the hub or
// of another tunnel of the box; nothing is dialled.
func TestTCPRefuseBoucleEtTunnel(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, c := fournisseurTCP(t, ecoute, "192.168.1.2/32", "fd00:1::2/128", "10.99.0.0/24")
	f.etat.Tunnel = &agentproto.Tunnel{IP: "10.200.0.7", Reseau: "10.200.0.0/24"}
	for _, cible := range []string{
		"127.0.0.1:2222", "127.0.0.2:22", "[::1]:22",
		"10.200.0.1:22", "10.200.0.7:22", "10.200.0.200:2222",
		"192.168.1.2:22", "[fd00:1::2]:22", "10.99.0.3:22",
	} {
		_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: cible})
		if !errors.Is(err, ErrCibleRefusee) {
			t.Errorf("cible %q : %v", cible, err)
		}
	}
	if len(c.composees) != 0 {
		t.Fatalf("composé : %v", c.composees)
	}
	// The box's real addresses include loopback.
	boucle := false
	for _, p := range reseauxBoitier() {
		boucle = boucle || p == netip.MustParsePrefix("127.0.0.1/32")
	}
	if !boucle {
		t.Fatalf("127.0.0.1 absente de %v", reseauxBoitier())
	}
}

// TestTCPAdresseInternet: the box reaches any literal address its
// routing leads to, public ones included (web screen of a site's public
// address, owner's decision overriding C1 of the v1 audit); it still
// refuses link-local, multicast and its tunnels' networks, without
// dialling.
func TestTCPAdresseInternet(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, c := fournisseurTCP(t, ecoute, "192.168.1.2/32")
	publiques := []string{"74.95.233.166:80", "8.8.8.8:53", "192.0.2.10:22", "172.32.0.1:22", "[2606:4700::1111]:443"}
	for i, cible := range publiques {
		fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: uint32(30 + i), Type: agentproto.TypeTCP, Cible: cible})
		if err != nil {
			t.Fatalf("%s : %v", cible, err)
		}
		fl.Close()
		if c.composees[i] != cible {
			t.Fatalf("composé %q pour %q", c.composees[i], cible)
		}
	}
	for _, cible := range []string{"169.254.10.1:22", "169.254.169.254:80", "[fe80::1]:22", "224.0.0.1:22",
		"255.255.255.255:80", "100.64.0.1:22"} {
		_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: cible})
		if !errors.Is(err, ErrCibleRefusee) {
			t.Errorf("cible %q : %v", cible, err)
		}
	}
	if len(c.composees) != len(publiques) {
		t.Fatalf("composé : %v", c.composees)
	}
}

// TestTCPRefuseCibleIllisible: no name resolved, no non-canonical form
// (mapped IPv4, leading zeros, hexadecimal notation, zone), no address
// without a port; nothing is dialled.
func TestTCPRefuseCibleIllisible(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, c := fournisseurTCP(t, ecoute)
	for _, cible := range []string{
		"", "sw-acces-01:22", "localhost:22", "[::ffff:192.0.2.10]:22", "[::ffff:127.0.0.1]:22",
		"192.0.2.010:22", "0x7f000001:22", "[fe80::1%eth0]:22", "192.0.2.10", "192.0.2.10:0",
		"192.0.2.10:ssh", " 192.0.2.10:22", "224.0.0.1:22", "0.0.0.0:22",
	} {
		_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: cible})
		if !errors.Is(err, ErrCibleRefusee) || err.Error() != "cible refusée" {
			t.Errorf("cible %q : %v", cible, err)
		}
	}
	if len(c.composees) != 0 {
		t.Fatalf("composé : %v", c.composees)
	}
}

// TestCibleSSHInchangee: CibleSSH still reaches the box's sshd, even if
// loopback is among its addresses.
func TestCibleSSHInchangee(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, c := fournisseurTCP(t, ecoute, "127.0.0.1/32", "::1/128")
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	fl.Write([]byte("SSH-2"))
	if recu, err := io.ReadAll(fl); err != nil || string(recu) != "SSH-2" {
		t.Fatalf("reçu %q, %v", recu, err)
	}
	if len(c.composees) != 1 || c.composees[0] != ecoute.Addr().String() {
		t.Fatalf("composé : %v", c.composees)
	}
	if agentproto.CibleSSH != "127.0.0.1:22" || delaiTCP != 5*time.Second {
		t.Fatalf("CibleSSH %q, délai %v", agentproto.CibleSSH, delaiTCP)
	}
}
