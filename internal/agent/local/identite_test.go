package local

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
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

func TestCleUserAuth(t *testing.T) {
	cleTest, _ := nouvelleCle(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "auth")
	os.WriteFile(f, []byte("publickey ssh-rsa AAAAB3NzaC1yc2E\npublickey "+cleTest+"\n"), 0o600)
	if c := LireCleUserAuth(f); c != cleTest {
		t.Fatalf("%q", c)
	}
	os.WriteFile(f, []byte("password\n"), 0o600)
	if c := LireCleUserAuth(f); c != "" {
		t.Fatalf("mot de passe : %q", c)
	}
	if c := LireCleUserAuth(""); c != "" {
		t.Fatalf("sans fichier : %q", c)
	}
}

func TestCleReconnue(t *testing.T) {
	cleTest, emp := nouvelleCle(t)
	autre, _ := nouvelleCle(t)
	f := &Faux{Cles: map[string]agentproto.CleSSH{emp: {UtilisateurID: 7, Identifiant: identTest, Nom: nomTest, Ligne: cleTest, Empreinte: emp}}}
	id, e := identiteSSH(f, cleTest)
	if id.UtilisateurID != 7 || id.Identifiant != identTest || id.Nom != nomTest || id.Origine != "ssh" || e != emp {
		t.Fatalf("%+v %q", id, e)
	}
	// Clé inconnue du hub ou mot de passe : « tech (mot de passe) ».
	for _, cle := range []string{"", autre} {
		id, _ := identiteSSH(f, cle)
		if id.UtilisateurID != 0 || id.Identifiant != "tech" || id.Nom != "tech (mot de passe)" || id.Origine != "ssh" {
			t.Fatalf("%q : %+v", cle, id)
		}
	}

	// Par la socket : la clé lue dans SSH_USER_AUTH fait l'identité,
	// celle transmise par l'appelant est ignorée.
	auth := filepath.Join(t.TempDir(), "auth")
	os.WriteFile(auth, []byte("publickey "+cleTest+"\n"), 0o600)
	t.Setenv("SSH_USER_AUTH", auth)
	c := parLaSocket(t, f)
	if _, err := c.DeposerFichier(Identite{UtilisateurID: 1, Identifiant: "admin"}, "x.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != identTest+" fichier.depot x.txt" {
		t.Fatalf("journal : %v", j)
	}
	if err := c.ConnexionSSH(agentproto.SSHConnexion{UtilisateurID: 1, Empreinte: "SHA256:faux", Origine: "192.0.2.40", Action: "entree"}); err != nil {
		t.Fatal(err)
	}
	if l := f.Connexions; len(l) != 1 || l[0].UtilisateurID != 7 || l[0].Empreinte != emp || l[0].Origine != "192.0.2.40" {
		t.Fatalf("%+v", l)
	}
}
