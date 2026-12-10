package clesssh

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLiteBoxGetsNoSSHKeys: no key list for a lite box (there is no tech
// account on its host), at its connection or in a round, without a log
// line.
func TestLiteBoxGetsNoSSHKeys(t *testing.T) {
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	ajouterCle(t, d, lea)
	full := creerBoitier(t, d, "Relais-04", &nord)
	lite := creerBoitier(t, d, "Unifi-01", &nord)
	agents.SetLite(lite, agentproto.CapShell)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(full)
	agents.Connecter(lite)
	s.tour(context.Background())
	sent := map[int64]int{}
	for _, e := range agents.Envois() {
		if e.Message.Type == agentproto.TClesSSH {
			sent[e.BoitierID]++
		}
	}
	if sent[full] == 0 || sent[lite] != 0 {
		t.Fatalf("key lists sent: %v", sent)
	}
	if strings.Contains(logs.String(), "clesssh:") {
		t.Fatalf("errors logged for the lite box:\n%s", logs.String())
	}
}
