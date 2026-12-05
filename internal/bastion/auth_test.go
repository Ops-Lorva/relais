package bastion

import (
	"bytes"
	"context"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestCleInconnue : clé d'un autre, clé retirée, compte désactivé,
// utilisateur inconnu : la connexion est refusée. Les clés sont relues à
// chaque authentification.
func TestCleInconnue(t *testing.T) {
	b := nouveauBanc(t)
	refuser := func(quoi, utilisateur string, cle ssh.Signer) {
		t.Helper()
		if c, err := b.connecter(utilisateur, ssh.PublicKeys(cle)); err == nil {
			c.Close()
			t.Fatalf("%s : connexion acceptée", quoi)
		}
	}
	refuser("clé inconnue", "lea", cleTest(t))
	refuser("clé d'un autre", "lea", b.marc)
	refuser("utilisateur inconnu", "personne", b.lea)
	refuser("identifiant vide", "", b.lea)

	if _, err := b.d.DB.Exec(`UPDATE cles_ssh SET retiree_le = 1 WHERE utilisateur_id = 1`); err != nil {
		t.Fatal(err)
	}
	refuser("clé retirée", "lea", b.lea)

	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	refuser("compte désactivé", "marc", b.marc)
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
}

// TestCompteDesactiveApresConnexion : un compte désactivé après la
// connexion n'ouvre plus de rebond.
func TestCompteDesactiveApresConnexion(t *testing.T) {
	b := nouveauBanc(t)
	cl := b.client(t, "lea", b.lea)
	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if c, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		c.Close()
		t.Fatal("rebond d'un compte désactivé")
	}
}

// TestLimiteEssais : au-delà des essais permis par minute, une adresse
// est refusée avant toute authentification, même avec une bonne clé.
func TestLimiteEssais(t *testing.T) {
	b := nouveauBanc(t)
	intrus := cleTest(t)
	for i := 0; i < essaisMax; i++ {
		if c, err := b.connecter("lea", ssh.PublicKeys(intrus)); err == nil {
			c.Close()
			t.Fatal("clé inconnue acceptée")
		}
	}
	if c, err := b.connecter("lea", ssh.PublicKeys(b.lea)); err == nil {
		c.Close()
		t.Fatal("adresse non limitée")
	}
}

// TestCleHoteStable : la clé d'hôte est tirée une fois, scellée en base,
// et reprise telle quelle ensuite.
func TestCleHoteStable(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	s2, err := NouveauServeur(ctx, b.d)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s2.CleHote().Marshal(), b.s.CleHote().Marshal()) {
		t.Fatal("clé d'hôte changée")
	}
	if b.s.CleHote().Type() != ssh.KeyAlgoED25519 {
		t.Fatalf("type %s", b.s.CleHote().Type())
	}
	pub, err := CleHote(ctx, b.d)
	if err != nil || !bytes.Equal(pub.Marshal(), b.s.CleHote().Marshal()) {
		t.Fatalf("CleHote : %v", err)
	}
	valeur, chiffre, err := store.LireReglage(ctx, b.d.DB, cleReglage)
	if err != nil || !chiffre || len(valeur) == 0 {
		t.Fatalf("réglage %s : chiffré %v, %v", cleReglage, chiffre, err)
	}
}

// TestRebondParGroupe : Marc (site 2) rebondit vers Relais-01 (site 1)
// dès que le site 1 lui vient d'un groupe, et plus une fois le groupe
// archivé ; les droits sont relus à chaque rebond.
func TestRebondParGroupe(t *testing.T) {
	b := nouveauBanc(t)
	cl := b.client(t, "marc", b.marc)
	if c, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		c.Close()
		t.Fatal("rebond hors de ses sites")
	}
	g := apptest.AccorderGroupe(t, b.d.DB, 2, "Région Nord", 1)
	c, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatalf("rebond par groupe : %v", err)
	}
	c.Close()
	apptest.ArchiverGroupe(t, b.d.DB, g)
	if c, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		c.Close()
		t.Fatal("rebond après archivage du groupe")
	}
}
