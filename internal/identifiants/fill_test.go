package identifiants

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestForWebFill: a credential of the site (its own, or a box's there)
// that the account sees, with a password; nothing else, and nothing
// journaled here.
func TestForWebFill(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	site := ajouter(t, d, Identifiant{Nom: "Pare-feu", Portee: PorteeSite, SiteID: 1}, complet())
	box := ajouter(t, d, Identifiant{Nom: "Relais-04 local", Portee: PorteeBoitier, BoitierID: 4}, map[string]string{agentproto.ChampPass: "b0x-pass"})
	other := ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	noPass := ajouter(t, d, Identifiant{Nom: "SNMP", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampSNMP: "public"})

	name, user, pass, err := ForWebFill(ctx, d, marcNord, 1, site)
	if err != nil || name != "Pare-feu" || user != "admin" || pass != mdpEssai {
		t.Fatalf("site credential: %q %q %v", name, user, err)
	}
	if _, user, pass, err := ForWebFill(ctx, d, marcNord, 1, box); err != nil || user != "" || pass != "b0x-pass" {
		t.Fatalf("box credential: %q %v", user, err)
	}
	for what, c := range map[string]struct {
		site, id int64
	}{"another site's": {1, other}, "without password": {1, noPass}, "asked for another site": {2, site}, "unknown": {1, 999}} {
		if _, _, _, err := ForWebFill(ctx, d, admin, c.site, c.id); !errors.Is(err, ErrIntrouvable) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// Marc does not see site 2: its credentials do not exist for him.
	if _, _, _, err := ForWebFill(ctx, d, marcNord, 2, other); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("unseen site: %v", err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action LIKE 'journal.credential_%' AND action != 'journal.credential_created'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d journal lines", n)
	}
}

// TestFillChoices: the credentials offered to type, with a password, by
// name; never a value.
func TestFillChoices(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	a := ajouter(t, d, Identifiant{Nom: "Pare-feu", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "SNMP", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampSNMP: "public"})
	b := ajouter(t, d, Identifiant{Nom: "Caméras", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampPass: "x"})
	ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	l, err := FillChoices(ctx, d, marcNord, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].ID != b || l[0].Name != "Caméras" || l[1].ID != a {
		t.Fatalf("%+v", l)
	}
}
