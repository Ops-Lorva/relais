package identifiants

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestSecretsSysteme : sans utilisateur (exécution lancée par le hub),
// un identifiant ne sort que dans la portée du boîtier visé (global, son
// site, lui, son port) et s'il n'est pas retiré ; chaque sortie est
// journalisée, acteur « système », sans valeur.
func TestSecretsSysteme(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	global := ajouter(t, d, Identifiant{Nom: "Global", Portee: PorteeGlobal}, complet())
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
		{global, 4, "", true}, {nord, 4, "console2", true}, {port, 4, "console1", true}, {b5, 5, "", true},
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
	if n != 4 {
		t.Errorf("journal : %d ligne(s), 4 attendues", n)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE detail LIKE ?`, "%"+mdpEssai+"%").Scan(&n)
	if n != 0 {
		t.Error("secret dans le journal")
	}
}
