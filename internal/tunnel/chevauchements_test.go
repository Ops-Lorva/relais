package tunnel

import (
	"context"
	"net/netip"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// sansInterfaces remplace les interfaces du conteneur par reseaux pendant le test.
func sansInterfaces(t *testing.T, reseaux ...string) {
	t.Helper()
	avant := interfacesConteneur
	t.Cleanup(func() { interfacesConteneur = avant })
	interfacesConteneur = func() ([]netip.Prefix, error) {
		var r []netip.Prefix
		for _, s := range reseaux {
			r = append(r, netip.MustParsePrefix(s))
		}
		return r, nil
	}
}

func TestChevauchements(t *testing.T) {
	sansInterfaces(t, "127.0.0.1/8", "10.79.0.5/24")
	d := apptest.Deps(t)
	d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.77.0.0/16")}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (nom, reseau_json) VALUES
		('Relais-04', '{"profil":"dhcp","adresses":["10.77.0.40/24"],"passerelle":"10.77.0.254","voisin":null}'),
		('Relais-05', '{"profil":"dhcp","adresses":["192.0.2.7/24"],"passerelle":"","voisin":null}'),
		('Relais-06', 'illisible')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (nom, reseau_json, revoque_le) VALUES
		('Relais-07', '{"adresses":["10.77.0.41/24"]}', 1)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conflits, err := Chevauchements(ctx, d, netip.MustParsePrefix("10.77.0.0/24"))
	if err != nil {
		t.Fatal(err)
	}
	attendus := []Conflit{
		{Reseau: netip.MustParsePrefix("10.77.0.0/16"), Source: "hote"},
		{Reseau: netip.MustParsePrefix("10.77.0.0/24"), Source: "boitier:Relais-04"},
	}
	if len(conflits) != len(attendus) {
		t.Fatalf("conflits = %+v", conflits)
	}
	for i := range attendus {
		if conflits[i] != attendus[i] {
			t.Fatalf("conflit %d = %+v, %+v attendu", i, conflits[i], attendus[i])
		}
	}
	conflits, err = Chevauchements(ctx, d, netip.MustParsePrefix("10.79.0.0/24"))
	if err != nil || len(conflits) != 1 || conflits[0].Source != "conteneur" || conflits[0].Reseau.String() != "10.79.0.0/24" {
		t.Fatalf("conflits = %+v, %v", conflits, err)
	}
	if conflits, _ := Chevauchements(ctx, d, netip.MustParsePrefix("10.80.0.0/24")); len(conflits) != 0 {
		t.Fatalf("conflits = %+v", conflits)
	}
}

func TestProposer(t *testing.T) {
	sansInterfaces(t, "127.0.0.1/8")
	d := apptest.Deps(t)
	ctx := context.Background()
	if p, err := Proposer(ctx, d); err != nil || p.String() != "10.77.0.0/24" {
		t.Fatalf("proposition = %v, %v", p, err)
	}
	d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.77.0.0/24")}
	if p, err := Proposer(ctx, d); err != nil || p.String() != "10.78.0.0/24" {
		t.Fatalf("proposition = %v, %v", p, err)
	}
	d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.64.0.0/11")}
	if p, err := Proposer(ctx, d); err != nil || p.String() != "10.96.0.0/24" {
		t.Fatalf("proposition = %v, %v", p, err)
	}
	d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if p, err := Proposer(ctx, d); err == nil {
		t.Fatalf("proposition %v dans un 10/8 occupé", p)
	}
}

func TestValiderReseau(t *testing.T) {
	for s, ok := range map[string]bool{
		"10.77.0.0/24":    true,
		"172.16.0.0/16":   true,
		"192.168.10.0/28": true,
		"10.77.0.1/24":    false, // pas l'adresse de réseau
		"10.0.0.0/8":      false, // trop grand
		"10.77.0.0/29":    false, // trop petit
		"192.0.2.0/24":    false, // public
		"fd00::/64":       false,
	} {
		if err := ValiderReseau(netip.MustParsePrefix(s)); (err == nil) != ok {
			t.Errorf("ValiderReseau(%s) = %v", s, err)
		}
	}
}
