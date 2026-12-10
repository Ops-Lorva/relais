package bastion

import (
	"context"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestPublication: without a setting in the database, the environment; a
// value in the database goes before; RELAIS_SSH_LISTEN=off cuts
// everything.
func TestPublication(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	d.Cfg.SSHListen, d.Cfg.URLPublique = "0.0.0.0:2222", "https://relais.example.com"

	p, err := LirePublication(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if p.Coupe || p.Ecoute != "0.0.0.0:2222" || p.Port != "2222" || p.Hote != "relais.example.com" || p.PortPublie != "2222" || p.Adresse != "" {
		t.Fatalf("défaut : %+v", p)
	}

	d.Cfg.SSHHote, d.Cfg.SSHPort = "ssh.example.com", "2522"
	if p, _ = LirePublication(ctx, d); p.Hote != "ssh.example.com" || p.PortPublie != "2522" || p.AdresseDefaut != "ssh.example.com:2522" {
		t.Fatalf("RELAIS_SSH_HOST : %+v", p)
	}

	if err := EnregistrerPublication(ctx, d, "2600", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ = LirePublication(ctx, d); p.Ecoute != "0.0.0.0:2600" || p.Port != "2600" || p.Hote != "ssh.example.com" || p.PortPublie != "2522" {
		t.Fatalf("port en base, adresse de l'environnement : %+v", p)
	}

	if err := EnregistrerPublication(ctx, d, "2600", "hub.example.org"); err != nil {
		t.Fatal(err)
	}
	if p, _ = LirePublication(ctx, d); p.Hote != "hub.example.org" || p.PortPublie != "2600" || p.Adresse != "hub.example.org" {
		t.Fatalf("adresse en base sans port : port d'écoute attendu : %+v", p)
	}

	if err := EnregistrerPublication(ctx, d, "2600", "[2001:db8::7]:2700"); err != nil {
		t.Fatal(err)
	}
	if p, _ = LirePublication(ctx, d); p.Hote != "2001:db8::7" || p.PortPublie != "2700" {
		t.Fatalf("adresse IPv6 en base : %+v", p)
	}

	// Emptying the address gives back the environment's.
	if err := EnregistrerPublication(ctx, d, "2600", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ = LirePublication(ctx, d); p.Hote != "ssh.example.com" || p.Adresse != "" {
		t.Fatalf("adresse vidée : %+v", p)
	}

	d.Cfg.SSHListen = ""
	if p, _ = LirePublication(ctx, d); !p.Coupe || p.Ecoute != "" {
		t.Fatalf("off : %+v", p)
	}
}

// TestPublicationInvalide: port out of range, unreadable address.
func TestPublicationInvalide(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	d.Cfg.SSHListen = ":2222"
	for _, c := range []struct{ port, adresse string }{
		{"0", ""}, {"65536", ""}, {"abc", ""}, {"22 ", ""}, {"", ""},
		{"2222", "a b"}, {"2222", "hôte:0"}, {"2222", "[x"}, {"2222", "a:b:c:d"}, {"2222", "h\nProxyCommand x"}, {"2222", "-oProxyCommand=x"},
	} {
		if err := EnregistrerPublication(ctx, d, c.port, c.adresse); err == nil {
			t.Errorf("port %q, adresse %q acceptés", c.port, c.adresse)
		}
	}
	var n int
	if err := d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle IN (?, ?)`, reglagePort, reglageAdresse).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d réglage(s) écrit(s) : %v", n, err)
	}
}
