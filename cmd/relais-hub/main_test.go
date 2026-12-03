package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
)

var (
	cleA = []byte("relais-cle-A-de-test-32-octets-!")
	cleB = []byte("relais-cle-B-de-test-32-octets-!")
)

func temoin(t *testing.T, d *app.Deps) []byte {
	t.Helper()
	var b []byte
	if err := d.DB.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDemarrageCleIncorrecte(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}

	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	avant := temoin(t, d)
	d.DB.Close()

	// Redémarrage avec la même clé : accepté, témoin inchangé.
	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(temoin(t, d), avant) {
		t.Fatal("témoin réécrit avec la même clé")
	}
	d.DB.Close()

	cfg.Cle = cleB
	if _, err := demarrer(ctx, cfg); !errors.Is(err, chiffrement.ErrMauvaiseCle) {
		t.Fatalf("clé B : %v, ErrMauvaiseCle attendue", err)
	}

	cfg.Cle = cleA
	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	if !bytes.Equal(temoin(t, d), avant) {
		t.Fatal("témoin modifié par le démarrage refusé")
	}
}

func TestDemarrageMarqueSessionsInterrompues(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Session laissée ouverte par un hub planté.
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (1, 'Relais-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO sessions_terminal (id, boitier_id, port_id, debut) VALUES (1, 1, 'console1', 1764700000)`); err != nil {
		t.Fatal(err)
	}
	d.DB.Close()

	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	var fin, interrompue int64
	if err := d.DB.QueryRow(`SELECT IFNULL(fin, 0), interrompue FROM sessions_terminal WHERE id = 1`).Scan(&fin, &interrompue); err != nil {
		t.Fatal(err)
	}
	if fin == 0 || interrompue != 1 {
		t.Fatalf("fin=%d interrompue=%d", fin, interrompue)
	}
}
