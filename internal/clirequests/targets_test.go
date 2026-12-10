package clirequests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/cliguard"
)

// TestTargets: the site's devices whose address is declared on one of its
// boxes, one entry per box and protocol; the same rights as Submit.
func TestTargets(t *testing.T) {
	b := newBench(t)
	now := time.Now().Unix()
	b.exec(`INSERT INTO site_equipements (site_id, nom, type, adresse, cree_le, modifie_le) VALUES (?, 'printer', 'autre', '10.0.0.50', ?, ?)`, b.site, now, now)
	b.exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (?, 'telnet', '10.0.0.2', 23, 1)`, b.box)
	b.exec(`UPDATE site_equipements SET marque = 'Proxmox' WHERE id = ?`, b.equip)
	l, err := Targets(context.Background(), b.d, b.owner(), b.site)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	for i, c := range []string{"ssh:10.0.0.2", "telnet:10.0.0.2"} {
		x := l[i]
		if x.EquipmentID != b.equip || x.Name != "sw-core" || x.Connection != c || x.BoxID != b.box || x.BoxName != "Relais-04" ||
			!x.BoxOnline || x.Address != "10.0.0.2" {
			t.Errorf("%d: %+v", i, x)
		}
	}
	// The platform and the credential are the connection's, not the record's.
	if x := l[0]; x.Platform != cliguard.IOS || x.CredentialID != b.credential || x.NeedsHuman {
		t.Errorf("ssh: %+v", x)
	}
	if x := l[1]; x.Platform != cliguard.Unknown || x.CredentialID != 0 || !x.NeedsHuman {
		t.Errorf("telnet without platform nor credential: %+v", x)
	}
	u := b.owner()
	u.Sites = nil
	if _, err := Targets(context.Background(), b.d, u, b.site); !errors.Is(err, ErrNotFound) {
		t.Fatalf("site not seen: %v", err)
	}
	u = b.owner()
	delete(u.Droits, "ssh.declare")
	if _, err := Targets(context.Background(), b.d, u, b.site); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without ssh.declare: %v", err)
	}
}

// TestListByKey: a key's requests only.
func TestListByKey(t *testing.T) {
	b := newBench(t)
	r := b.mustSubmit("conf t", "end")
	other := b.exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Desk', 'h9', 1)`, b.user)
	l, err := List(context.Background(), b.d, Filter{UserID: b.user, APIKeyID: b.key})
	if err != nil || len(l) != 1 || l[0].ID != r.ID {
		t.Fatalf("%v %+v", err, l)
	}
	if l, _ = List(context.Background(), b.d, Filter{UserID: b.user, APIKeyID: other}); len(l) != 0 {
		t.Fatalf("other key: %+v", l)
	}
}
