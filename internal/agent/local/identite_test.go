package local

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// nouvelleCle rend une ligne de clé ed25519 (« ssh-ed25519 AAAA… ») et son
// empreinte, calculée à part.
func nouvelleCle(t *testing.T) (string, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var blob []byte
	for _, champ := range [][]byte{[]byte("ssh-ed25519"), pub} {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(champ)))
		blob = append(blob, champ...)
	}
	s := sha256.Sum256(blob)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob), "SHA256:" + base64.RawStdEncoding.EncodeToString(s[:])
}

func TestEmpreinteCle(t *testing.T) {
	cleTest, emp := nouvelleCle(t)
	e, err := EmpreinteCle(cleTest + " jdupont@portable")
	if err != nil || e != emp {
		t.Fatalf("%q %v", e, err)
	}
	_, b64, _ := strings.Cut(cleTest, " ")
	for _, l := range []string{"", "ssh-ed25519", "ssh-ed25519 pas*du*base64", `command="sh" ` + cleTest, "ssh-rsa " + b64} {
		if _, err := EmpreinteCle(l); err == nil {
			t.Fatalf("%q acceptée", l)
		}
	}
}

func TestIdentiteAnonyme(t *testing.T) {
	if id := identiteSSH(); id.UtilisateurID != 0 || id.Identifiant != "tech" || id.Nom != "tech (SSH)" || id.Origine != "ssh" {
		t.Fatalf("%+v", id)
	}
}

// TestIdentiteNonFalsifiable : la clé publique d'un collègue n'est pas un
// secret. Envoyée dans la requête ou posée dans SSH_USER_AUTH (fichier de
// tech), elle ne donne jamais son identité : l'appelant reste « tech ».
func TestIdentiteNonFalsifiable(t *testing.T) {
	cleCollegue, emp := nouvelleCle(t)
	f := &Faux{Cles: map[string]agentproto.CleSSH{emp: {UtilisateurID: 7, Identifiant: identTest, Nom: nomTest, Ligne: cleCollegue, Empreinte: emp}}}
	chemin := servirTest(t, f)
	admettre(t, uint32(os.Getuid()))

	// Requête écrite à la main, la clé du collègue dans « cle ».
	nc, err := net.Dial("unix", chemin)
	if err != nil {
		t.Fatal(err)
	}
	if err := ecrireLigne(nc, map[string]any{"op": "journal", "cle": cleCollegue, "args": argsJournal{"essai", "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := lireReponse(bufio.NewReader(nc), nil); err != nil {
		t.Fatal(err)
	}
	nc.Close()

	// Client du menu, SSH_USER_AUTH réécrit par tech avec la clé du collègue.
	auth := filepath.Join(t.TempDir(), "auth")
	os.WriteFile(auth, []byte("publickey "+cleCollegue+"\n"), 0o600)
	t.Setenv("SSH_USER_AUTH", auth)
	c, err := Client(chemin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeposerFichier(Identite{UtilisateurID: 7, Identifiant: identTest}, "x.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if j := f.Journaux(); len(j) != 2 || j[0] != "tech essai x" || j[1] != "tech fichier.depot x.txt" {
		t.Fatalf("journal : %v", j)
	}

	// La connexion remontée au hub n'est rattachée à personne.
	if err := c.ConnexionSSH(agentproto.SSHConnexion{UtilisateurID: 7, Empreinte: emp, Origine: "192.0.2.40", Action: "entree"}); err != nil {
		t.Fatal(err)
	}
	if l := f.Connexions; len(l) != 1 || l[0].UtilisateurID != 0 || l[0].Empreinte != "" || l[0].Origine != "192.0.2.40" {
		t.Fatalf("%+v", l)
	}
}
