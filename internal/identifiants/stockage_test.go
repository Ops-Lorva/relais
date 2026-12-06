package identifiants

import (
	"bytes"
	"context"
	"errors"
	"log"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea      = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
)

// Valeurs d'essai : aucune ne doit sortir du coffre ailleurs que par Secrets.
const (
	mdpEssai    = "Tr0ub4dor&3-mdp"
	enableEssai = "En4ble-secret-77"
)

// preparer : sites 1 (Clinique Nord) et 2 (Cabinet Est), boîtiers 4
// (site 1, ports console1 et console2) et 5 (site 2), utilisateurs.
func preparer(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 1, 'x', 0),
			(3, 'marc@exemple.fr', 'Marc', 'technicien', 0, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 1)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (4, 'Relais-04', 1), (5, 'Relais-05', 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (4, 'console1', 'Switch cœur'), (4, 'console2', '')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// ajouter crée un identifiant par le stockage, sans passer par les pages :
// creer pour la portée site, inserer pour les portées boîtier et port
// (existantes avant la 0.7, plus créées).
func ajouter(t *testing.T, d *app.Deps, i Identifiant, v map[string]string) int64 {
	t.Helper()
	ecrire := creer
	if i.Portee != PorteeSite {
		ecrire = inserer
	}
	id, err := ecrire(context.Background(), d, admin, i, v)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func complet() map[string]string {
	return map[string]string{agentproto.ChampUser: "admin", agentproto.ChampPass: mdpEssai, agentproto.ChampEnable: enableEssai}
}

// TestScelle : en base, les valeurs sont scellées, jamais en clair.
func TestScelle(t *testing.T) {
	d := preparer(t)
	id := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	var u, m, e []byte
	if err := d.DB.QueryRow(`SELECT utilisateur, mdp, enable FROM identifiants WHERE id = ?`, id).Scan(&u, &m, &e); err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{u, m, e} {
		if len(b) == 0 || bytes.Contains(b, []byte(mdpEssai)) || bytes.Contains(b, []byte(enableEssai)) || bytes.Contains(b, []byte("admin")) {
			t.Errorf("valeur non scellée : %q", b)
		}
	}
	var cle, snmp []byte
	d.DB.QueryRow(`SELECT cle_ssh, snmp FROM identifiants WHERE id = ?`, id).Scan(&cle, &snmp)
	if cle != nil || snmp != nil {
		t.Errorf("champs vides scellés : %q %q", cle, snmp)
	}
}

func TestPorteeControlee(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	cas := []Identifiant{
		{Nom: "", Portee: PorteeGlobal},
		{Nom: "x", Portee: "monde"},
		{Nom: "x", Portee: PorteeSite, SiteID: 9},
		{Nom: "x", Portee: PorteeBoitier, BoitierID: 9},
		{Nom: "x", Portee: PorteePort, BoitierID: 4, Port: "console9"},
	}
	for _, i := range cas {
		if _, err := inserer(ctx, d, admin, i, complet()); err == nil {
			t.Errorf("%+v accepté", i)
		}
	}
	id, err := inserer(ctx, d, admin, Identifiant{Nom: "x", Portee: PorteePort, BoitierID: 4, Port: "console1", SiteID: 2}, complet())
	if err != nil {
		t.Fatal(err)
	}
	var site, boitier any
	d.DB.QueryRow(`SELECT site_id, boitier_id FROM identifiants WHERE id = ?`, id).Scan(&site, &boitier)
	if site != nil || boitier != int64(4) {
		t.Errorf("cibles hors portée gardées : site %v, boîtier %v", site, boitier)
	}
}

// TestPasDeCreationGlobale : plus de portée « global » ; une création ne
// vise qu'un site (les portées boîtier et port existantes restent
// utilisables, on n'en crée plus) ; une modification ne passe pas un
// identifiant en global.
func TestPasDeCreationGlobale(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	for _, i := range []Identifiant{
		{Nom: "g", Portee: PorteeGlobal},
		{Nom: "b", Portee: PorteeBoitier, BoitierID: 4},
		{Nom: "p", Portee: PorteePort, BoitierID: 4, Port: "console1"},
		{Nom: "s", Portee: PorteeSite},
	} {
		if _, err := creer(ctx, d, admin, i, complet()); !errors.Is(err, ErrPortee) {
			t.Errorf("%+v : %v", i, err)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants`); n != 0 {
		t.Fatalf("%d identifiant(s) créé(s)", n)
	}
	id := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	if err := modifier(ctx, d, admin, id, Identifiant{Nom: "Nord", Portee: PorteeGlobal}, nil, nil); !errors.Is(err, ErrPortee) {
		t.Errorf("passage en global : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE portee = 'global'`); n != 0 {
		t.Errorf("global : %d", n)
	}
}

func TestModifierGardeLesValeurs(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	id := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	// Champs laissés vides : valeurs gardées ; effacer : retirée.
	if err := modifier(ctx, d, admin, id, Identifiant{Nom: "Nord 2", Portee: PorteeSite, SiteID: 1},
		map[string]string{agentproto.ChampUser: "root"}, []string{agentproto.ChampEnable}); err != nil {
		t.Fatal(err)
	}
	s, err := Secrets(ctx, d, admin, id)
	if err != nil {
		t.Fatal(err)
	}
	if s[agentproto.ChampUser] != "root" || s[agentproto.ChampPass] != mdpEssai {
		t.Errorf("secrets après modification : %v", s)
	}
	if _, ok := s[agentproto.ChampEnable]; ok {
		t.Errorf("enable non effacé : %v", s)
	}
}

func TestSecretsJournalises(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	var sortie bytes.Buffer
	log.SetOutput(&sortie)
	t.Cleanup(func() { log.SetOutput(nil) })
	id := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())

	s, err := Secrets(ctx, d, marcNord, id)
	if err != nil {
		t.Fatal(err)
	}
	attendu := map[string]string{agentproto.ChampUser: "admin", agentproto.ChampPass: mdpEssai, agentproto.ChampEnable: enableEssai}
	if len(s) != len(attendu) {
		t.Errorf("secrets : %v (champs vides absents attendus)", s)
	}
	for k, v := range attendu {
		if s[k] != v {
			t.Errorf("%s = %q", k, s[k])
		}
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE acteur_id = 3 AND action = 'journal.credential_used' AND detail = 'Switchs Nord'`).Scan(&n)
	if n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE detail LIKE ? OR detail LIKE ?`, "%"+mdpEssai+"%", "%"+enableEssai+"%").Scan(&n)
	if n != 0 {
		t.Error("secret dans le journal")
	}
	if bytes.Contains(sortie.Bytes(), []byte(mdpEssai)) || bytes.Contains(sortie.Bytes(), []byte(enableEssai)) {
		t.Errorf("secret dans les logs : %s", sortie.String())
	}
	if _, err := Secrets(ctx, d, nil, id); !errors.Is(err, ErrRefuse) {
		t.Errorf("anonyme : %v", err)
	}
}
