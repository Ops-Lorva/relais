package agent

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestOuvrirWebAttacks: the box's web screen refuses the box's own
// addresses, its tunnel to the hub and its other tunnels, and the refused
// forms; a valid public or private address goes as far as the screen
// service (absent here: unavailable, so not refused).
func TestOuvrirWebAttacks(t *testing.T) {
	ecoute := ecouteEcho(t)
	f, _ := fournisseurTCP(t, ecoute, "192.168.1.2/32", "fd00:1::2/128", "10.99.0.0/24", "127.0.0.1/32")
	f.cfg.SocketWeb = filepath.Join(t.TempDir(), "absent.sock")
	ouvrir := func(cible string) error {
		fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 5, Type: agentproto.TypeWeb, Cible: cible})
		if fl != nil {
			fl.Close()
		}
		return err
	}
	for _, c := range []string{
		"http://192.168.1.2/", "http://[fd00:1::2]/", "http://10.99.0.7/", "https://10.99.0.1:8443/",
		"http://100.64.0.1/", "http://100.64.0.7:8080/", "http://100.64.0.255/", // tunnel to the hub, 100.64.0.0/24
		"http://127.0.0.1/", "http://localhost/", "http://[::1]/", "http://0.0.0.0/", "http://169.254.169.254/",
		"http://224.0.0.1/", "http://255.255.255.255/", "http://user:p@8.8.8.8/", "ftp://8.8.8.8/", "http://8.8.8.8",
		"HTTP://8.8.8.8/", "http://8.8.8.8:80/",
	} {
		if err := ouvrir(c); !errors.Is(err, ErrCibleRefusee) {
			t.Errorf("%s: %v, want refused", c, err)
		}
	}
	for _, c := range []string{"http://8.8.8.8/", "https://74.95.233.166:8443/x", "http://10.0.0.5/", "http://[2606:4700::1111]/", "http://100.65.0.1/"} {
		if err := ouvrir(c); errors.Is(err, ErrCibleRefusee) || err == nil {
			t.Errorf("%s: %v, want not refused (no screen service)", c, err)
		}
	}
	// Networks refused to the session's browser: the hub's tunnel and the box.
	r := f.reseauxInterditsWeb()
	for _, want := range []string{"100.64.0.0/24", "192.168.1.2/32", "10.99.0.0/24", "127.0.0.1/32"} {
		if !slices.Contains(r, want) {
			t.Errorf("reseauxInterditsWeb without %s: %v", want, r)
		}
	}
}
