package docsite

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/identifiants"
)

// TestWebTargets: the devices attached to a credential, with every
// address they hold (primary, interfaces, ports) and the open ports the
// last port scan of the address's network read; nothing for a device
// without a credential, a removed one or another site's.
func TestWebTargets(t *testing.T) {
	d, _ := hub(t)
	for _, q := range []string{
		`INSERT INTO identifiants (id, nom, portee, site_id, cree_le, modifie_le, retire_le) VALUES (9, 'Removed', 'site', 1, 1, 1, 2)`,
		`INSERT INTO site_reseaux (id, site_id, nom, sous_reseau, cree_le, modifie_le) VALUES (1, 1, 'LAN', '192.168.9.0/24', 1, 1), (2, 1, 'Mgmt', '10.9.0.0/24', 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, adresse, interfaces, ports, identifiant_id, cree_le, modifie_le, retire_le) VALUES
			(1, 1, 'SW-01', 'switch', '192.168.9.2', '[{"nom":"vlan20","adresse":"10.9.0.2"},{"nom":"lo","adresse":""}]', 8, 7, 1, 1, NULL),
			(2, 1, 'CAM-01', 'camera', '192.168.9.8', '', 1, NULL, 1, 1, NULL),
			(3, 1, 'AP-01', 'borne', '192.168.9.30', '', 1, 7, 1, 1, NULL),
			(4, 1, 'OLD-01', 'switch', '192.168.9.40', '', 1, 7, 1, 1, 5),
			(5, 1, 'SW-02', 'switch', '192.168.9.3', '', 1, 9, 1, 1, NULL),
			(6, 2, 'SW-EST', 'switch', '192.168.9.2', '', 1, 8, 1, 1, NULL),
			(7, 1, 'PDU-01', 'autre', '', '', 1, 7, 1, 1, NULL)`,
		`INSERT INTO site_ports (equipement_id, numero, face, adresse) VALUES (1, 8, 'avant', '192.168.9.252')`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	brut, _ := json.Marshal(agentproto.ResultatOutil{Hotes: []agentproto.HoteScan{{IP: "192.168.9.2", Ports: []int{22, 443}}, {IP: "192.168.9.8", Ports: []int{80}}}})
	scelle, err := d.Cles.Sceller(brut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le, resultat) VALUES ('o-ports', 1, 'scan', '{"profil":"ports-courants","cible":"192.168.9.0/24"}', 3600, 3700, ?)`, scelle); err != nil {
		t.Fatal(err)
	}
	if identifiants.WebTargets == nil {
		t.Fatal("identifiants.WebTargets not set")
	}
	got, err := identifiants.WebTargets(context.Background(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []identifiants.WebTarget{
		{Device: "AP-01", CredentialID: 7, Addresses: []identifiants.WebAddress{{IP: "192.168.9.30", Scanned: true}}},
		{Device: "PDU-01", CredentialID: 7},
		{Device: "SW-01", CredentialID: 7, Addresses: []identifiants.WebAddress{
			{IP: "192.168.9.2", Scanned: true, Ports: []int{22, 443}}, {IP: "10.9.0.2"}, {IP: "192.168.9.252", Scanned: true}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v\nwant\n%+v", got, want)
	}
}
