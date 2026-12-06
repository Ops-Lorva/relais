package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Chaque page de gestion s'ouvre avec son droit, et avec lui seul ; un
// compte limité à certains sites n'exerce aucun droit de gestion.
func TestDroitsParPage(t *testing.T) {
	d := apptest.Deps(t)
	h := Nouveau(d, passerelle.New(d))
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (10, 'Clinique Nord')`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 10)`,
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (50, 'Essai', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, tous_sites, mdp_hash, cree_le) VALUES (7, 'ines@example.test', 'Inès', 'technicien', 50, 1, 'x', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES (?, 7, ?, ?, 'ok')`,
		store.HashJeton("jeton-ines"), time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	code := func(chemin string) int {
		r := httptest.NewRequest("GET", chemin, nil)
		r.AddCookie(&http.Cookie{Name: "relais_session", Value: "jeton-ines"})
		return servir(h, r).Code
	}
	accorder := func(codes ...string) {
		t.Helper()
		if _, err := d.DB.Exec(`UPDATE groupe_droits SET retire_le = 2 WHERE groupe_id = 50 AND retire_le IS NULL`); err != nil {
			t.Fatal(err)
		}
		for _, c := range codes {
			if _, err := d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, ?, 1)`, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	pages := []struct{ droit, chemin string }{
		{droits.WebOuvrir, "/devices/1/web"},
		{droits.OutilsLancer, "/devices/1/tools"},
		{droits.SessionsSiennes, "/sessions"},
		{droits.JournalVoir, "/audit"},
		{droits.SitesGerer, "/sites/new"},
		{droits.SitesGerer, "/sites/groups"},
		{droits.BoitiersGerer, "/devices/new"},
		{droits.ScriptsGerer, "/settings/sources"},
		{droits.UtilisateursGerer, "/settings/users"},
		{droits.UtilisateursGerer, "/settings/rights"},
		{droits.ReglagesGerer, "/settings/devices"},
		{droits.ReglagesGerer, "/settings/network"},
		{droits.ReglagesGerer, "/settings/notifications"},
		{droits.ReglagesGerer, "/settings/data"},
	}
	// Sans aucun droit : le boîtier se voit, rien d'autre ne s'ouvre.
	if c := code("/devices/1"); c != http.StatusOK {
		t.Fatalf("fiche du boîtier sans droit : %d", c)
	}
	for _, p := range pages {
		if c := code(p.chemin); c != http.StatusForbidden {
			t.Errorf("sans droit, %s : %d", p.chemin, c)
		}
	}
	for _, p := range pages {
		accorder(p.droit)
		if c := code(p.chemin); c != http.StatusOK {
			t.Errorf("%s avec %s : %d", p.chemin, p.droit, c)
		}
		// Le droit n'ouvre que ses pages.
		for _, q := range pages {
			if q.droit != p.droit {
				if c := code(q.chemin); c != http.StatusForbidden {
					t.Errorf("%s avec %s seul : %d", q.chemin, p.droit, c)
				}
			}
		}
	}
	// Compte limité à un site : les droits de terrain restent, la gestion
	// tombe.
	accorder(droits.WebOuvrir, droits.JournalVoir, droits.ReglagesGerer, droits.UtilisateursGerer)
	for _, q := range []string{`UPDATE utilisateurs SET tous_sites = 0 WHERE id = 7`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (7, 10)`} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if c := code("/devices/1/web"); c != http.StatusOK {
		t.Errorf("compte limité, Web sur son site : %d", c)
	}
	for _, p := range []string{"/audit", "/settings/devices", "/settings/users", "/settings/rights"} {
		if c := code(p); c != http.StatusForbidden {
			t.Errorf("compte limité, %s : %d", p, c)
		}
	}
}
