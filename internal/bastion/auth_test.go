package bastion

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestCleInconnue: someone else's key, removed key, disabled account,
// unknown user: the connection is refused. The keys are reread at each
// authentication.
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

// TestCompteDesactiveApresConnexion: an account disabled after the
// connection no longer opens a jump.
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

// TestLimiteEssais: beyond the attempts allowed per minute, an address is
// refused before any authentication, even with a good key.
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

// TestCleHoteStable: the host key is drawn once, sealed in the database,
// and reused as is afterwards.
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

// TestRebondParGroupe: Marc (site 2) jumps to Relais-01 (site 1) as soon
// as site 1 comes to him from a group, and no longer once the group is
// archived; the rights are reread at each jump.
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

// TestRefusJournalise: a refused key is written to the audit log with
// the client's address and the user name typed, bounded per address
// (journal.EcrireEchec).
func TestRefusJournalise(t *testing.T) {
	journal.OublierEchecs()
	b := nouveauBanc(t)
	for range 3 {
		if c, err := b.connecter("lea", ssh.PublicKeys(cleTest(t))); err == nil {
			c.Close()
			t.Fatal("connexion acceptée")
		}
	}
	var n int
	var detail string
	if err := b.d.DB.QueryRow(`SELECT COUNT(*), MAX(detail) FROM journal WHERE action = 'journal.ssh_jump_refused' AND acteur_id IS NULL`).Scan(&n, &detail); err != nil {
		t.Fatal(err)
	}
	if n != 1 || !strings.Contains(detail, "lea") || !strings.Contains(detail, "127.0.0.1") {
		t.Fatalf("%d lignes, %q", n, detail)
	}
}
