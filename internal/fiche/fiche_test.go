package fiche

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Sites: []int64{1}}
)

// donnees prépare : Clinique Nord (1), Cabinet Est (2) ; Relais-04 sur
// Clinique Nord (agent 0.6.1, clé reconnue), Relais-02 sur Cabinet Est,
// Relais-03 sans site, Relais-05 révoqué.
func donnees(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 1, 'x', 0),
			(3, 'marc@exemple.fr', 'Marc', 'technicien', 0, 'x', 0),
			(4, 'paul@exemple.fr', 'Paul', 'technicien', 0, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 1)`,
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel, reseau_json, version_agent, profil_actif, confiance, vu_le, cree_le, revoque_le) VALUES
			(4, 'Relais-04', 1, '10.77.0.14', '{"profil":"Siège","adresses":["192.0.2.3/24"],"passerelle":"192.0.2.1"}', '0.6.1', 'Siège', '{"cles":["k1"]}', 100, 0, NULL),
			(2, 'Relais-02', 2, '10.77.0.3', NULL, '0.7.0', NULL, NULL, 0, 0, NULL),
			(3, 'Relais-03', NULL, NULL, NULL, NULL, NULL, NULL, 0, 0, NULL),
			(5, 'Relais-05', 1, NULL, NULL, NULL, NULL, NULL, 0, 0, 50)`,
		`INSERT INTO cles_publication (id, publique, cree_le) VALUES ('k1', 'pub', 10)`,
		`INSERT INTO identifiants (nom, portee, site_id) VALUES ('a', 'site', 1), ('b', 'site', 1), ('c', 'site', 2)`,
		`UPDATE identifiants SET archive_le = 5 WHERE nom = 'b'`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestTeteBoitier(t *testing.T) {
	d := donnees(t)
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	tb, err := Boitier(context.Background(), d, admin, 4)
	if err != nil {
		t.Fatal(err)
	}
	if tb.Nom != "Relais-04" || tb.Site != "Clinique Nord" || tb.SiteID == nil || *tb.SiteID != 1 {
		t.Errorf("identité : %+v", tb)
	}
	if !tb.EnLigne || tb.IPTunnel != "10.77.0.14" || tb.CoteClient != "192.0.2.3/24" || tb.Profil != "Siège" || tb.Passerelle != "192.0.2.1" {
		t.Errorf("état et réseau : %+v", tb)
	}
	if tb.Version != "0.6.1" || !tb.AMettreAJour || tb.AgentIndice != "ui.device.update.connections" {
		t.Errorf("agent : %q, à mettre à jour %v", tb.Version, tb.AMettreAJour)
	}
	if tb.Signature != "ui.device.trust.reconnue" {
		t.Errorf("signature : %q", tb.Signature)
	}
	if !tb.PeutAgir {
		t.Error("admin ne peut pas agir")
	}
	tb, err = Boitier(context.Background(), d, admin, 2)
	if err != nil {
		t.Fatal(err)
	}
	if tb.AMettreAJour || tb.EnLigne || tb.Signature != "ui.device.trust.unknown" {
		t.Errorf("Relais-02 : %+v", tb)
	}
}

func TestTeteBoitierDroits(t *testing.T) {
	d := donnees(t)
	ctx := context.Background()
	for _, c := range []struct {
		u  *app.Utilisateur
		id int64
	}{
		{marcNord, 2}, // autre site
		{admin, 5},    // révoqué
		{admin, 99},   // inconnu
		{nil, 4},      // sans compte
	} {
		if _, err := Boitier(ctx, d, c.u, c.id); !errors.Is(err, ErrIntrouvable) {
			t.Errorf("boîtier %d pour %v : err = %v, veut ErrIntrouvable", c.id, c.u, err)
		}
	}
	for _, id := range []int64{4, 3} {
		tb, err := Boitier(ctx, d, marcNord, id)
		if err != nil {
			t.Errorf("Marc, boîtier %d : %v", id, err)
		}
		if id == 3 && tb.PeutAgir {
			t.Error("technicien : agir sur un boîtier sans site")
		}
	}
}

func TestTeteSite(t *testing.T) {
	d := donnees(t)
	ctx := context.Background()
	ts, err := Site(ctx, d, admin, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Relais-05 révoqué ne compte pas ; « b » archivé non plus. Accès :
	// Bruno (admin), Léa (tous les sites), Marc (direct), pas Paul.
	if ts.Nom != "Clinique Nord" || ts.Boitiers != 1 || ts.Identifiants != 1 || ts.Acces != 3 || !ts.Admin {
		t.Errorf("site : %+v", ts)
	}
	if _, err := Site(ctx, d, marcNord, 2); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("site d'un autre : %v", err)
	}
	if _, err := Site(ctx, d, admin, 99); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("site inconnu : %v", err)
	}
	if ts, err := Site(ctx, d, marcNord, 1); err != nil || ts.Admin {
		t.Errorf("Marc sur son site : %+v, %v", ts, err)
	}
}
