package deuxfa

import (
	"context"
	"slices"
	"testing"
	"time"
)

// TestPurgerDefis : seuls les défis WebAuthn expirés (ceux que
// consommerDefi refuse) sont supprimés, utilisés ou non ; un défi encore
// valable reste, même déjà utilisé.
func TestPurgerDefis(t *testing.T) {
	d := deps(t)
	ctx := context.Background()
	maintenant := time.Now()
	for _, x := range []struct {
		id      string
		expire  time.Time
		utilise any
	}{
		{"expire", maintenant.Add(-time.Minute), nil},
		{"expire-utilise", maintenant.Add(-time.Hour), maintenant.Add(-2 * time.Hour).Unix()},
		{"a-l-instant", maintenant, nil},
		{"valable", maintenant.Add(time.Minute), nil},
		{"valable-utilise", maintenant.Add(time.Minute), maintenant.Unix()},
	} {
		if _, err := d.DB.Exec(`INSERT INTO defis_webauthn (id, usage, donnees, cree_le, expire_le, utilise_le) VALUES (?, 'connexion', '{}', ?, ?, ?)`,
			x.id, maintenant.Add(-dureeDefi).Unix(), x.expire.Unix(), x.utilise); err != nil {
			t.Fatal(err)
		}
	}
	n, err := PurgerDefis(ctx, d, maintenant)
	if err != nil || n != 3 {
		t.Fatalf("%d défis purgés (%v), 3 attendus", n, err)
	}
	rows, err := d.DB.Query(`SELECT id FROM defis_webauthn ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var restes []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		restes = append(restes, id)
	}
	if !slices.Equal(restes, []string{"valable", "valable-utilise"}) {
		t.Fatalf("défis restants %v", restes)
	}
}
