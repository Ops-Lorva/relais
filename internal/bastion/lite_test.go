package bastion

import (
	"context"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestJumpToLiteBoxRefused: the jump would land on the host's own sshd;
// refused with its reason, without requesting a stream.
func TestJumpToLiteBoxRefused(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b.d.Agents.(*apptest.FauxAgents).SetLite(1)
	_, err := b.client(t, "lea", b.lea).Dial("tcp", "relais-01:22")
	if err == nil {
		t.Fatal("jump to a lite box")
	}
	if !strings.Contains(err.Error(), "lite") {
		t.Fatalf("reason: %v", err)
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d streams opened", n)
	}
}

// TestSSHConfigSkipsLiteBoxes: no Host block for a lite box.
func TestSSHConfigSkipsLiteBoxes(t *testing.T) {
	d := hubConfig(t)
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b, err := ConfigSSH(context.Background(), d, lea, "lea", "~/.ssh/relais.conf", "fr")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Host Relais-01\n") {
		t.Fatalf("Host block for a lite box:\n%s", b)
	}
}
