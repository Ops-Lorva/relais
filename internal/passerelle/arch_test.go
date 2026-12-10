package passerelle

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestBonjourArch: the architecture announced in bonjour is recorded at
// each connection; absent (old agent) or unknown, the known value
// (pairing log, read by majagent) stays.
func TestBonjourArch(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	saluer := func(arch string) {
		t.Helper()
		a := h.connecter(t, jeton)
		a.envoyer(agentproto.TBonjour, agentproto.Bonjour{
			VersionProto: agentproto.VersionProto, VersionAgent: "0.5.1", NomHote: "relais-06", Arch: arch, Etat: etatTest(),
		})
		a.attendre(agentproto.TBienvenue)
	}
	lire := func() string {
		t.Helper()
		var arch string
		if err := h.d.DB.QueryRow(`SELECT IFNULL(arch, '') FROM boitiers WHERE id = ?`, id).Scan(&arch); err != nil {
			t.Fatal(err)
		}
		return arch
	}
	saluer("")
	if a := lire(); a != "" {
		t.Fatalf("arch = %q sans annonce", a)
	}
	saluer("arm64")
	if a := lire(); a != "arm64" {
		t.Fatalf("arch = %q, arm64 attendu", a)
	}
	saluer("armhf")
	if a := lire(); a != "armhf" {
		t.Fatalf("arch = %q, armhf attendu", a)
	}
	for _, autre := range []string{"", "mips", "arm"} {
		saluer(autre)
		if a := lire(); a != "armhf" {
			t.Fatalf("arch = %q après %q, armhf gardé attendu", a, autre)
		}
	}
}
