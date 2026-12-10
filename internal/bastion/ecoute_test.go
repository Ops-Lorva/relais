package bastion

import (
	"context"
	"net"
	"testing"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// portLibre returns a local TCP port free at the time of the call.
func portLibre(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}

// TestDemarrerPortEnBase: the port chosen in the database goes before
// RELAIS_SSH_LISTEN; if it does not open, the environment's is used.
func TestDemarrerPortEnBase(t *testing.T) {
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	// The started servers leave acces's list at the end of the test.
	var demarres []*app.Deps
	defer func() {
		for _, d := range demarres {
			if s, ok := d.Rebond.(*Serveur); ok {
				acces.Retirer(s)
			}
		}
	}()
	d := apptest.Deps(t)
	demarres = append(demarres, d)
	env, base := portLibre(t), portLibre(t)
	d.Cfg.SSHListen = "127.0.0.1:" + env
	if err := EnregistrerPublication(ctx, d, base, ""); err != nil {
		t.Fatal(err)
	}
	if err := Demarrer(ctx, d); err != nil {
		t.Fatal(err)
	}
	if d.Rebond == nil || d.Rebond.Ecoute() != "127.0.0.1:"+base {
		t.Fatalf("écoute %v, port %s attendu", d.Rebond, base)
	}

	// Port in the database taken: fall back to the environment.
	d2 := apptest.Deps(t)
	demarres = append(demarres, d2)
	pris, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pris.Close()
	_, portPris, _ := net.SplitHostPort(pris.Addr().String())
	env2 := portLibre(t)
	d2.Cfg.SSHListen = "127.0.0.1:" + env2
	if err := EnregistrerPublication(ctx, d2, portPris, ""); err != nil {
		t.Fatal(err)
	}
	if err := Demarrer(ctx, d2); err != nil {
		t.Fatal(err)
	}
	if d2.Rebond == nil || d2.Rebond.Ecoute() != "127.0.0.1:"+env2 {
		t.Fatalf("repli : écoute %v, port %s attendu", d2.Rebond, env2)
	}

	// RELAIS_SSH_LISTEN=off: nothing, despite the database.
	d3 := apptest.Deps(t)
	d3.Cfg.SSHListen = ""
	if err := EnregistrerPublication(ctx, d3, portLibre(t), ""); err != nil {
		t.Fatal(err)
	}
	if err := Demarrer(ctx, d3); err != nil || d3.Rebond != nil {
		t.Fatalf("off : %v, %v", d3.Rebond, err)
	}
}

// TestRouvrirEcoute: the new port is open, the old one closed; an SSH
// connection already open through the old port keeps jumping.
func TestRouvrirEcoute(t *testing.T) {
	b := nouveauBanc(t)
	ancienne := b.adresse
	if b.s.Ecoute() != ancienne {
		t.Fatalf("écoute %q, %q attendu", b.s.Ecoute(), ancienne)
	}
	avant := b.client(t, "lea", b.lea)

	if err := b.s.Rouvrir("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	nouvelle := b.s.Ecoute()
	if nouvelle == "" || nouvelle == ancienne {
		t.Fatalf("écoute %q après réouverture", nouvelle)
	}
	attendreQue(t, func() bool {
		c, err := net.Dial("tcp", ancienne)
		if err == nil {
			c.Close()
		}
		return err != nil
	})

	b.adresse = nouvelle
	apres := b.client(t, "lea", b.lea)
	for _, cl := range []interface {
		Dial(string, string) (net.Conn, error)
	}{avant, apres} {
		conn, err := cl.Dial("tcp", "relais-01:22")
		if err != nil {
			t.Fatal(err)
		}
		if l := lireBanniere(t, conn); l != banniere {
			t.Fatalf("bannière %q", l)
		}
		conn.Close()
	}
}

// TestRouvrirPortPris: a port already taken leaves the old listener open
// and returns the error.
func TestRouvrirPortPris(t *testing.T) {
	b := nouveauBanc(t)
	pris, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pris.Close()
	if err := b.s.Rouvrir(pris.Addr().String()); err == nil {
		t.Fatal("port pris accepté")
	}
	if b.s.Ecoute() != b.adresse {
		t.Fatalf("écoute %q, %q attendu", b.s.Ecoute(), b.adresse)
	}
	b.client(t, "lea", b.lea)
}

// TestRouvrirApresArret: after the stop, nothing is open any more.
func TestRouvrirApresArret(t *testing.T) {
	b := nouveauBanc(t)
	b.arreter()
	if err := b.s.Rouvrir("127.0.0.1:0"); err == nil {
		t.Fatal("réouverture acceptée après l'arrêt")
	}
	if e := b.s.Ecoute(); e != "" {
		t.Fatalf("écoute %q après l'arrêt", e)
	}
}
