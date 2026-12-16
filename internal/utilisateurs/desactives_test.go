package utilisateurs

import (
	"strings"
	"testing"
)

// TestListeCacheDesactives: disabled accounts are hidden from the list;
// the "Désactivés (N)" chip, there only when N > 0, shows them, and
// their sheet still opens.
func TestListeCacheDesactives(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	compte(t, d, "Alba", "technicien")
	corps := requete(h, "GET", "/settings/users", nil, admin).Body.String()
	if strings.Contains(corps, "?disabled=1") {
		t.Error("filtre sans compte désactivé")
	}
	otto, _ := compte(t, d, "Otto", "technicien")
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = ?`, otto)
	corps = requete(h, "GET", "/settings/users", nil, admin).Body.String()
	if !strings.Contains(corps, ">Alba<") || strings.Contains(corps, ">Otto<") {
		t.Error("compte désactivé listé par défaut")
	}
	if !strings.Contains(corps, `href="/settings/users?disabled=1" aria-pressed="false">Désactivés (1)</a>`) {
		t.Error("filtre Désactivés (1) absent")
	}
	corps = requete(h, "GET", "/settings/users?disabled=1", nil, admin).Body.String()
	if !strings.Contains(corps, ">Otto<") || !strings.Contains(corps, `href="/settings/users" aria-pressed="true">Désactivés (1)</a>`) {
		t.Error("filtre : compte désactivé absent")
	}
	if w := requete(h, "GET", "/settings/users/"+itoa(otto), nil, admin); w.Code != 200 || !strings.Contains(w.Body.String(), "Otto") {
		t.Errorf("fiche du compte désactivé : %d", w.Code)
	}
}

// TestJournalPersonnesDesactivees: the log's person selector keeps a
// disabled account that has entries, after the active ones, and drops
// one without any.
func TestJournalPersonnesDesactivees(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	alba, _ := compte(t, d, "Zora", "technicien")
	otto, _ := compte(t, d, "Abel", "technicien")
	muet, _ := compte(t, d, "Aaron", "technicien")
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id IN (?, ?)`, otto, muet)
	if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur, acteur_id, action) VALUES (1, 'Abel', ?, 'x')`, otto); err != nil {
		t.Fatal(err)
	}
	corps := requete(h, "GET", "/audit", nil, admin).Body.String()
	z, a := strings.Index(corps, `value="`+itoa(alba)+`"`), strings.Index(corps, `value="`+itoa(otto)+`"`)
	if z < 0 || a < 0 || a < z {
		t.Errorf("Zora %d, Abel %d : le désactivé doit suivre les actifs", z, a)
	}
	if strings.Contains(corps, `value="`+itoa(muet)+`"`) {
		t.Error("désactivé sans trace proposé")
	}
}
