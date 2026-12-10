package techniciens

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

// TestLiteBoxGetsNoTechnicians: no list (no PIN, no box key drawn) for a
// lite box, at its connection or in a round, without a log line.
func TestLiteBoxGetsNoTechnicians(t *testing.T) {
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	choisir(t, d, lea, "58392040")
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
		if e.Message.Type == agentproto.TTechniciens {
			sent[e.BoitierID]++
		}
	}
	if sent[full] == 0 || sent[lite] != 0 {
		t.Fatalf("technicians sent: %v", sent)
	}
	var cle []byte
	d.DB.QueryRow(`SELECT cle_pin FROM boitiers WHERE id = ?`, lite).Scan(&cle)
	if len(cle) != 0 {
		t.Fatal("a PIN key was drawn for the lite box")
	}
	if strings.Contains(logs.String(), "techniciens:") {
		t.Fatalf("errors logged for the lite box:\n%s", logs.String())
	}
}
