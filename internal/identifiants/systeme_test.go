package identifiants

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestSecretsSysteme: without a user (execution launched by the hub), a
// credential only goes out within the targeted box's scope (its site,
// itself, its port), never a global one, and if it is not removed; each
// output is logged, actor "système", without a value.
func TestSecretsSysteme(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	global := globalArchive(t, d, "Global")
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	est := ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	b5 := ajouter(t, d, Identifiant{Nom: "Relais-05", Portee: PorteeBoitier, BoitierID: 5}, complet())
	port := ajouter(t, d, Identifiant{Nom: "Console 1", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())
	retire := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeSite, SiteID: 1}, complet())
	if err := retirer(ctx, d, admin, retire); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id      int64
		boitier int64
		port    string
		ok      bool
	}{
		{global, 4, "", false}, {nord, 4, "console2", true}, {port, 4, "console1", true}, {b5, 5, "", true},
		{est, 4, "", false}, {b5, 4, "", false}, {port, 4, "console2", false}, {port, 4, "", false},
		{retire, 4, "", false}, {nord, 99, "", false}, {12345, 4, "", false},
	} {
		s, err := SecretsSysteme(ctx, d, c.boitier, c.port, c.id, "h-0001 inventaire")
		if c.ok && (err != nil || s[agentproto.ChampPass] != mdpEssai) {
			t.Errorf("identifiant %d vers %d/%q : %v", c.id, c.boitier, c.port, err)
		}
		if !c.ok && (err == nil || !errors.Is(err, ErrRefuse) || s != nil) {
			t.Errorf("identifiant %d vers %d/%q accepté : %v", c.id, c.boitier, c.port, err)
		}
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE acteur_id IS NULL AND acteur = 'système' AND action = 'journal.credential_used'
		AND detail LIKE '% · h-0001 inventaire'`).Scan(&n)
	if n != 3 {
		t.Errorf("journal : %d ligne(s), 3 attendues", n)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE detail LIKE ?`, "%"+mdpEssai+"%").Scan(&n)
	if n != 0 {
		t.Error("secret dans le journal")
	}
}
