package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestCibleTCPRefusee : toute cible autre que 127.0.0.1:22 est refusée
// (« cible refusée »), sans connexion tentée.
func TestCibleTCPRefusee(t *testing.T) {
	ecoute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ecoute.Close()
	f := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{})
	f.cibleTCP = ecoute.Addr().String()
	for _, cible := range []string{"", ecoute.Addr().String(), "127.0.0.1:2222", "localhost:22", "[::1]:22",
		"10.0.0.1:22", "127.0.0.1:22 ", "127.0.0.1", "127.0.0.01:22", "0x7f000001:22"} {
		_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeTCP, Cible: cible})
		if !errors.Is(err, ErrCibleRefusee) || err.Error() != "cible refusée" {
			t.Fatalf("cible %q : %v", cible, err)
		}
	}
}

// TestTCPRelaie : les octets passent dans les deux sens ; la fin de la
// connexion rend EOF (« fin du flux ») ; rien n'écoute → « connexion refusée ».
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
