package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// cleTest draws an ed25519 key and returns its line (type and blob) and
// its fingerprint.
func cleTest(t *testing.T) (string, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cle, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cle))), ssh.FingerprintSHA256(cle)
}

// messageCles returns a cles_ssh message carrying the list.
func messageCles(t *testing.T, l agentproto.ClesSSH) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(agentproto.TClesSSH, l)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// recevoirCles has c process the list and returns the acknowledgements.
func recevoirCles(t *testing.T, c *Cles, l agentproto.ClesSSH) []agentproto.ClesSSHOK {
	t.Helper()
	var oks []agentproto.ClesSSHOK
	err := c.Gerer(messageCles(t, l), func(m agentproto.Message) error {
		var ok agentproto.ClesSSHOK
		if m.Type != agentproto.TClesSSHOK {
			t.Fatalf("réponse %q", m.Type)
		}
		if err := m.Lire(&ok); err != nil {
			t.Fatal(err)
		}
		oks = append(oks, ok)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return oks
}

func TestClesRecues(t *testing.T) {
	dossier := t.TempDir()
	c, err := ChargerCles(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Autorisees(UtilisateurCles); len(got) != 0 {
		t.Fatalf("sans liste : %q", got)
	}
	ligne, empreinte := cleTest(t)
	oks := recevoirCles(t, c, agentproto.ClesSSH{Version: 3, Cles: []agentproto.CleSSH{
		{UtilisateurID: 7, Identifiant: "lea", Nom: "Léa", Ligne: ligne, Empreinte: empreinte},
	}})
	if len(oks) != 1 || oks[0].Version != 3 {
		t.Fatalf("acquittements : %+v", oks)
	}
	if got := c.Autorisees(UtilisateurCles); len(got) != 1 || got[0] != ligne {
		t.Fatalf("clés : %q", got)
	}
	p, ok := c.Proprietaire(empreinte)
	if !ok || p.UtilisateurID != 7 || p.Identifiant != "lea" || p.Nom != "Léa" {
		t.Fatalf("propriétaire : %+v %v", p, ok)
	}
	if _, ok := c.Proprietaire("SHA256:inconnue"); ok {
		t.Error("empreinte inconnue reconnue")
	}
	st, err := os.Stat(filepath.Join(dossier, fichierCles))
	if err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("%s : %v %v", fichierCles, st, err)
	}
}

func TestCleMalformeeIgnoree(t *testing.T) {
	dossier := t.TempDir()
	c, _ := ChargerCles(dossier)
	bonne, empreinte := cleTest(t)
	autre, autreEmpreinte := cleTest(t)
	type_, blob, _ := strings.Cut(bonne, " ")
	brut, _ := base64.StdEncoding.DecodeString(blob)
	mauvaises := []string{
		`command="/bin/sh" ` + bonne,                // options
		`no-pty,command="id" ` + bonne,              // unquoted options at the start
		bonne + "\n" + `command="/bin/sh" ` + autre, // line feed
		bonne + "\r",           // carriage return
		bonne + " commentaire", // comment
		bonne + " ",            // extra space
		type_ + " " + base64.StdEncoding.EncodeToString(brut[:len(brut)-4]), // truncated blob
		type_ + " pas-du-base64!", // invalid blob
		"ssh-rsa " + blob,         // wrong announced type
		"",                        // empty
	}
	var cles []agentproto.CleSSH
	for i, l := range mauvaises {
		cles = append(cles, agentproto.CleSSH{UtilisateurID: int64(100 + i), Identifiant: "pirate", Ligne: l, Empreinte: empreinte})
	}
	cles = append(cles,
		agentproto.CleSSH{UtilisateurID: 7, Identifiant: "lea", Ligne: bonne, Empreinte: empreinte},
		// An announced fingerprint that is not the key's: ignored.
		agentproto.CleSSH{UtilisateurID: 8, Identifiant: "marc", Ligne: autre, Empreinte: empreinte},
	)
	recevoirCles(t, c, agentproto.ClesSSH{Version: 1, Cles: cles})

	got := c.Autorisees(UtilisateurCles)
	if len(got) != 1 || got[0] != bonne {
		t.Fatalf("clés : %q", got)
	}
	for _, l := range got {
		if strings.ContainsAny(l, "\n\r\"=,") {
			t.Errorf("ligne suspecte : %q", l)
		}
	}
	if p, ok := c.Proprietaire(empreinte); !ok || p.UtilisateurID != 7 {
		t.Errorf("propriétaire : %+v %v", p, ok)
	}
	if _, ok := c.Proprietaire(autreEmpreinte); ok {
		t.Error("clé à l'empreinte usurpée reconnue")
	}
}

func TestAutreUtilisateur(t *testing.T) {
	dossier := t.TempDir()
	c, _ := ChargerCles(dossier)
	ligne, empreinte := cleTest(t)
	recevoirCles(t, c, agentproto.ClesSSH{Version: 1, Cles: []agentproto.CleSSH{{UtilisateurID: 7, Identifiant: "lea", Ligne: ligne, Empreinte: empreinte}}})
	for _, u := range []string{"root", "relais", "relais-script", "lea", "", "tech ", "TECH"} {
		if got := c.Autorisees(u); len(got) != 0 {
			t.Errorf("%q : %q", u, got)
		}
	}
}

func TestHorsLigneGardeLesCles(t *testing.T) {
	dossier := t.TempDir()
	c, _ := ChargerCles(dossier)
	ligne, empreinte := cleTest(t)
	recevoirCles(t, c, agentproto.ClesSSH{Version: 4, Cles: []agentproto.CleSSH{{UtilisateurID: 7, Identifiant: "lea", Ligne: ligne, Empreinte: empreinte}}})

	// Restart without a link to the hub: the last list received holds.
	relu, err := ChargerCles(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if got := relu.Autorisees(UtilisateurCles); len(got) != 1 || got[0] != ligne {
		t.Fatalf("après relecture : %q", got)
	}
	if relu.Version() != 4 {
		t.Errorf("version %d", relu.Version())
	}
	// An empty list from the hub removes everything.
	recevoirCles(t, relu, agentproto.ClesSSH{Version: 5})
	if got := relu.Autorisees(UtilisateurCles); len(got) != 0 {
		t.Fatalf("après liste vide : %q", got)
	}
}
