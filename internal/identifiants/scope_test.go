package identifiants

import (
	"context"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestScopeValues: the secret values of every credential the hub could
// use through a box (its site's, its own, its ports'), never a user name,
// another site's, a removed one or a global; nothing is journaled.
func TestScopeValues(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	globalArchive(t, d, "Global")
	ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "SNMP Nord", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampSNMP: "comm-Nord-1"})
	ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, map[string]string{agentproto.ChampPass: "pass-Est-2"})
	ajouter(t, d, Identifiant{Nom: "Relais-04", Portee: PorteeBoitier, BoitierID: 4}, map[string]string{agentproto.ChampCleSSH: "key-box-4"})
	ajouter(t, d, Identifiant{Nom: "Console 2", Portee: PorteePort, BoitierID: 4, Port: "console2"}, map[string]string{agentproto.ChampPass: "pass-console-2"})
	retire := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampPass: "pass-old"})
	if err := retirer(ctx, d, admin, retire); err != nil {
		t.Fatal(err)
	}
	var before int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal`).Scan(&before)
	l, err := ScopeValues(ctx, d, 4)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{mdpEssai, enableEssai, "comm-Nord-1", "key-box-4", "pass-console-2"} {
		if !slices.Contains(l, want) {
			t.Errorf("without %q", want)
		}
	}
	for _, not := range []string{"admin", "pass-Est-2", "pass-old"} {
		if slices.Contains(l, not) {
			t.Errorf("with %q", not)
		}
	}
	var after int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal`).Scan(&after)
	if after != before {
		t.Error("journaled")
	}
	if l, err := ScopeValues(ctx, d, 99); err != nil || len(l) != 0 {
		t.Fatalf("unknown box: %q %v", l, err)
	}
}
