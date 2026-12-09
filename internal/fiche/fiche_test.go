package fiche

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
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

// TestTeteSiteEtatEtProfils : l'en-tête porte l'état des boîtiers du site
// (nom du seul boîtier, nombre en ligne) et le compteur des profils en
// cours : ceux du site et ceux de ses boîtiers.
func TestTeteSiteEtatEtProfils(t *testing.T) {
	d := donnees(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO profils_reseau (site_id, nom, contenu, version) VALUES (1, 'Vidéo', '{}', 1), (1, 'Bureaux', '{}', 1), (2, 'Est', '{}', 1)`,
		`INSERT INTO profils_reseau (site_id, nom, contenu, version, retire_le) VALUES (1, 'Ancien', '{}', 1, 5)`,
		`INSERT INTO profils_reseau (boitier_id, nom, contenu, version) VALUES (4, 'Propre', '{}', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ts, err := Site(ctx, d, admin, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Deux profils du site et celui, propre, de son boîtier.
	if ts.Profils != 3 || ts.Seul != "Relais-04" || ts.EnLigne != 0 {
		t.Errorf("hors ligne : %+v", ts)
	}
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	if ts, _ = Site(ctx, d, admin, 1); ts.EnLigne != 1 {
		t.Errorf("en ligne : %+v", ts)
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET site_id = 1 WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if ts, _ = Site(ctx, d, admin, 1); ts.Seul != "" || ts.Boitiers != 2 || ts.EnLigne != 1 {
		t.Errorf("deux boîtiers : %+v", ts)
	}
}

// TestOngletsScripts : Catalogue compte les scripts non retirés et ceux
// des sources actives ; Opérations, celles en attente du client sur les
// boîtiers visibles ; Fichiers, ceux des sources actives, n'apparaît que
// s'il y en a.
func TestOngletsScripts(t *testing.T) {
	d := donnees(t)
	for _, q := range []string{
		`INSERT INTO scripts (id, slug, nom, version, public, etat, importe_le, retire_le)
			VALUES (10, 'a', 'A', '1.0.0', 'client', 'publie', 0, NULL), (11, 'b', 'B', '1.0.0', 'client', 'brouillon', 0, 5)`,
		`INSERT INTO sources (id, nom, type, url, active) VALUES (101, 'S', 'archive', 'https://x.example.test', 1), (102, 'T', 'archive', 'https://y.example.test', 0)`,
		`INSERT INTO source_elements (source_id, type, chemin, revision) VALUES (101, 'script', 'a', 'r'), (102, 'script', 'b', 'r'), (101, 'fichier', 'c', 'r')`,
		`INSERT INTO operations (boitier_id, script_id, jusqua, annulee_le, lancee_le) VALUES
			(4, 10, 9999999999, NULL, NULL), (2, 10, 9999999999, NULL, NULL), (4, 10, 9999999999, 5, NULL),
			(4, 10, 9999999999, NULL, 5), (4, 10, 1, NULL, NULL)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	o, err := OngletsScripts(context.Background(), d, admin, OngletOperations)
	if err != nil {
		t.Fatal(err)
	}
	if len(o) != 4 || o[0].Compte != "2" || o[1].Compte != "2" || o[2].Compte != "" || !o[1].On || o[0].URL != "/scripts" || o[1].URL != "/operations" || o[2].URL != "/executions" ||
		o[3].URL != "/scripts/files" || o[3].Compte != "1" || o[3].Libelle != "Files" || o[3].On {
		t.Errorf("admin : %+v", o)
	}
	if o, _ = OngletsScripts(context.Background(), d, marcNord, OngletFichiers); o[1].Compte != "1" || o[0].On || !o[3].On {
		t.Errorf("Marc : %+v", o)
	}
	d.DB.Exec(`UPDATE source_elements SET disparu_le = 1 WHERE type = 'fichier'`)
	if o, _ = OngletsScripts(context.Background(), d, admin, OngletCatalogue); len(o) != 3 {
		t.Errorf("sans fichier de source : %+v", o)
	}
}

// TestBoitiersLancables : boîtiers visibles, non révoqués, en ligne, dont
// l'agent sert les scripts.
func TestBoitiersLancables(t *testing.T) {
	d := donnees(t)
	for _, id := range []int64{2, 3, 4, 5} {
		d.Agents.(*apptest.FauxAgents).Connecter(id)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.0' WHERE id = 3`)
	l, err := BoitiersLancables(context.Background(), d, admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].Nom != "Relais-02" || l[1].Nom != "Relais-04" || l[1].Site != "Clinique Nord" {
		t.Errorf("admin : %+v", l)
	}
	if l, _ = BoitiersLancables(context.Background(), d, marcNord); len(l) != 1 || l[0].ID != 4 {
		t.Errorf("Marc : %+v", l)
	}
}
