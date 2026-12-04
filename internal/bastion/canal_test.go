package bastion

import (
	"bufio"
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestJournalRebond : un rebond est tenu dans rebonds_ssh (clé, adresse,
// volume, raison de fin), écrit au journal à l'ouverture et à la
// fermeture, et publie terminal.ouvert.
func TestJournalRebond(t *testing.T) {
	b := nouveauBanc(t)
	recus := make(chan evenements.Evenement, 8)
	b.d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })

	c, err := b.client(t, "lea", b.lea).Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	lireBanniere(t, c)
	select {
	case e := <-recus:
		if e.Type != evenements.TerminalOuvert || e.BoitierID == nil || *e.BoitierID != 1 || e.ActeurID == nil || *e.ActeurID != 1 || e.Detail["type"] != "ssh" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(echeance(t)):
		t.Fatal("terminal.ouvert non publié")
	}
	var ouverts int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM rebonds_ssh WHERE fin IS NULL`).Scan(&ouverts)
	if ouverts != 1 {
		t.Fatalf("%d rebonds ouverts en base", ouverts)
	}

	if _, err := io.WriteString(c, "bonjour\n"); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(echeance(t)))
	if l, err := bufio.NewReader(c).ReadString('\n'); err != nil || l != "bonjour\n" {
		t.Fatalf("écho %q %v", l, err)
	}
	c.Close()

	var (
		utilisateur, boitier, entree, sortie int64
		empreinte, adresse                   string
		fin                                  sql.NullInt64
		raison                               sql.NullString
	)
	attendreQue(t, func() bool {
		err := b.d.DB.QueryRow(`SELECT utilisateur_id, boitier_id, empreinte, adresse, fin, octets_entree, octets_sortie, raison_fin FROM rebonds_ssh`).
			Scan(&utilisateur, &boitier, &empreinte, &adresse, &fin, &entree, &sortie, &raison)
		return err == nil && fin.Valid
	})
	if utilisateur != 1 || boitier != 1 || empreinte != ssh.FingerprintSHA256(b.lea.PublicKey()) || adresse != "127.0.0.1" {
		t.Fatalf("rebond %d %d %q %q", utilisateur, boitier, empreinte, adresse)
	}
	if entree != int64(len("bonjour\n")) || sortie != int64(len(banniere+"\r\n"+"bonjour\n")) {
		t.Fatalf("volume entrée %d, sortie %d", entree, sortie)
	}
	if raison.String != raisonFin {
		t.Fatalf("raison %q", raison.String)
	}

	rows, err := b.d.DB.Query(`SELECT action, acteur, detail FROM journal WHERE boitier_id = 1 AND action LIKE 'journal.ssh_jump%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lignes []string
	for rows.Next() {
		var action, acteur, detail string
		rows.Scan(&action, &acteur, &detail)
		if acteur != "Léa" {
			t.Fatalf("acteur %q", acteur)
		}
		lignes = append(lignes, action+" "+detail)
	}
	if len(lignes) != 2 || !strings.HasPrefix(lignes[0], "journal.ssh_jump 127.0.0.1") || !strings.HasPrefix(lignes[1], "journal.ssh_jump_end ") {
		t.Fatalf("journal %q", lignes)
	}
}

// TestRetraitPendantOuverture : un droit ou une clé retirés entre la
// vérification des droits et la réservation du rebond (la fermeture ne
// trouve alors rien à fermer) n'ouvrent pas de rebond : les droits sont
// relus une fois le rebond réservé.
func TestRetraitPendantOuverture(t *testing.T) {
	// retirer tourne dans le canal, hors du test : pas de t.Fatal.
	retraits := []struct {
		nom     string
		retirer func(b *banc) error
	}{
		{"droit sur le site", func(b *banc) error {
			_, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`)
			b.s.FermerUtilisateur(1, func(int64) bool { return false })
			return err
		}},
		{"clé", func(b *banc) error {
			_, err := b.d.DB.Exec(`UPDATE cles_ssh SET retiree_le = 1 WHERE utilisateur_id = 1`)
			b.s.FermerCle(1, ssh.FingerprintSHA256(b.lea.PublicKey()))
			return err
		}},
	}
	for _, c := range retraits {
		t.Run(c.nom, func(t *testing.T) {
			b := nouveauBanc(t)
			cl := b.client(t, "lea", b.lea)
			apresVerification = func() {
				if err := c.retirer(b); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { apresVerification = func() {} })
			if conn, err := cl.Dial("tcp", "relais-01:22"); err == nil {
				conn.Close()
				t.Fatal("rebond ouvert malgré le retrait")
			}
			// Le retrait de la clé ferme aussi la connexion : Dial échoue
			// avant que le canal ne rende sa réservation.
			attendreQue(t, func() bool { return b.s.nombre(1) == 0 })
			if n := b.nombreOuverts(); n != 0 {
				t.Fatalf("%d flux ouverts", n)
			}
		})
	}
}
