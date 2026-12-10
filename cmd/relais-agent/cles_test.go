package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestCommandeClesSSH(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	// No list received: nothing, and no error (sshd falls back to password).
	if err := lancer([]string{"cles-ssh", "tech"}, &out, dir); err != nil || out.Len() != 0 {
		t.Fatalf("sans liste : %q %v", out.String(), err)
	}

	var lignes []string
	var cles []agentproto.CleSSH
	for range 50 {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		k, _ := ssh.NewPublicKey(pub)
		l := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
		lignes = append(lignes, l)
		cles = append(cles, agentproto.CleSSH{UtilisateurID: 7, Identifiant: "lea", Ligne: l, Empreinte: ssh.FingerprintSHA256(k)})
	}
	cles = append(cles, agentproto.CleSSH{UtilisateurID: 9, Ligne: `command="/bin/sh" ` + lignes[0], Empreinte: cles[0].Empreinte})
	c, _ := agent.ChargerCles(dir)
	m, _ := agentproto.Nouveau(agentproto.TClesSSH, agentproto.ClesSSH{Version: 1, Cles: cles})
	if err := c.Gerer(m, func(agentproto.Message) error { return nil }); err != nil {
		t.Fatal(err)
	}

	debut := time.Now()
	if err := lancer([]string{"cles-ssh", "tech"}, &out, dir); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(debut); d > 100*time.Millisecond {
		t.Errorf("%v pour sortir les clés, sshd abandonne après 100 ms", d)
	}
	if out.String() != strings.Join(lignes, "\n")+"\n" {
		t.Fatalf("sortie : %q", out.String())
	}

	out.Reset()
	for _, args := range [][]string{{"cles-ssh", "root"}, {"cles-ssh"}, {"cles-ssh", "tech", "en-trop"}} {
		lancer(args, &out, dir)
		if out.Len() != 0 {
			t.Errorf("%v : %q", args, out.String())
		}
	}
}
