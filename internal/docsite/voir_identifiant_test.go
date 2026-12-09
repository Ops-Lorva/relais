package docsite

import (
	"net/url"
	"strings"
	"testing"
)

// La fiche d'un équipement propose de voir les valeurs de son identifiant,
// par l'adresse de révélation du coffre ; sans identifiant, rien.
func TestVoirIdentifiantSurLaFiche(t *testing.T) {
	d, envoyer := hub(t)
	if _, err := d.DB.Exec(`UPDATE identifiants SET mdp = x'01' WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"SW-V"}, "type": {"switch"}}, "marc")
	var id string
	if err := d.DB.QueryRow(`SELECT id FROM site_equipements WHERE nom = 'SW-V'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	const bloc = `data-reveler="/sites/1/credentials/7/reveal"`
	if c := envoyer("GET", "/sites/1/equipment/"+id, nil, "marc").Body.String(); strings.Contains(c, "data-reveler") {
		t.Error("bouton sans identifiant")
	}
	if _, err := d.DB.Exec(`UPDATE site_equipements SET identifiant_id = 7 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	c := envoyer("GET", "/sites/1/equipment/"+id, nil, "marc").Body.String()
	for _, m := range []string{bloc, `data-valeur="mdp">●●●●<`, `src="/static/js/reveler.js"`} {
		if !strings.Contains(c, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	// L'identifiant d'un autre site ne se révèle pas d'ici.
	if _, err := d.DB.Exec(`UPDATE identifiants SET mdp = x'01' WHERE id = 8`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE site_equipements SET identifiant_id = 8 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if c := envoyer("GET", "/sites/1/equipment/"+id, nil, "marc").Body.String(); strings.Contains(c, "data-reveler") {
		t.Error("identifiant d'un autre site proposé")
	}
}
