package identifiants

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestHistoriqueValeurs : une valeur remplacée ou effacée reste dans
// l'historique, scellée, avec la date et l'auteur ; une valeur reposée à
// l'identique n'y ajoute rien. La fiche liste les anciennes valeurs
// masquées ; leur révélation demande l'élévation et les droits
// « Identifiants » et « Voir les mots de passe », et se journalise.
func TestHistoriqueValeurs(t *testing.T) {
	d, h, c := hub(t)
	id := ajouter(t, d, Identifiant{Nom: "Pare-feu", Portee: PorteeSite, SiteID: 1}, complet())
	fiche := "/sites/1/credentials/" + strconv.FormatInt(id, 10)
	j := eleve(t, d, c[admin.ID])
	poster := func(f url.Values) {
		t.Helper()
		f.Set("nom", "Pare-feu")
		f.Set("elevation", j)
		if w := envoyer(h, "POST", fiche, f, c[admin.ID]); w.Code != http.StatusSeeOther {
			t.Fatalf("enregistrement : %d\n%s", w.Code, w.Body)
		}
	}
	historique := func() int {
		return compter(t, d, `SELECT COUNT(*) FROM identifiants_historique WHERE identifiant_id = ?`, id)
	}
	// Rien de posté, puis la même valeur : aucun changement, rien à garder.
	poster(url.Values{})
	poster(url.Values{"mdp": {mdpEssai}})
	if n := historique(); n != 0 {
		t.Fatalf("historique sans changement : %d", n)
	}
	// Nouveau mot de passe : l'ancien passe dans l'historique.
	poster(url.Values{"mdp": {"N0uveau-mdp"}})
	// Valeurs posées dans les champs (« revele ») : un champ vidé est
	// effacé, les autres, inchangés, ne bougent pas.
	poster(url.Values{"revele": {"1"}, "utilisateur": {"admin"}, "mdp": {"N0uveau-mdp"}})
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants_historique WHERE identifiant_id = ? AND champ = 'mdp' AND remplace_par = ? AND remplace_par_nom = ?`, id, admin.ID, admin.Nom); n != 1 {
		t.Errorf("ancien mot de passe : %d ligne(s)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants_historique WHERE identifiant_id = ? AND champ = 'enable'`, id); n != 1 || historique() != 2 {
		t.Errorf("enable effacé : %d ligne(s), %d en tout", n, historique())
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE id = ? AND enable IS NULL AND mdp IS NOT NULL AND utilisateur IS NOT NULL`, id); n != 1 {
		t.Errorf("identifiant après effacement")
	}
	// Scellé : jamais la valeur en clair en base.
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants_historique WHERE CAST(valeur AS TEXT) LIKE ?`, "%"+mdpEssai+"%"); n != 0 {
		t.Errorf("ancienne valeur en clair en base")
	}
	// Fiche : deux lignes masquées, l'auteur, jamais une valeur.
	corps := envoyer(h, "GET", fiche, nil, c[admin.ID]).Body.String()
	if strings.Count(corps, `data-valeur="h`) != 2 || !strings.Contains(corps, `data-reveler="`+fiche+`/history/reveal"`) ||
		!strings.Contains(corps, admin.Nom+"</span>") || strings.Contains(corps, mdpEssai) || strings.Contains(corps, enableEssai) {
		t.Errorf("fiche :\n%s", corps)
	}
	// Révélation : sous élévation, no-store, journalisée sans valeur.
	if w := reveler(h, fiche+"/history/reveal", "", c[admin.ID]); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("sans élévation : %d", w.Code)
	}
	w := reveler(h, fiche+"/history/reveal", j, c[admin.ID])
	var rep struct{ Valeurs map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("révélation : %d %v\n%s", w.Code, err, w.Body)
	}
	vues := map[string]bool{}
	for _, v := range rep.Valeurs {
		vues[v] = true
	}
	if len(rep.Valeurs) != 2 || !vues[mdpEssai] || !vues[enableEssai] {
		t.Errorf("anciennes valeurs : %d rendue(s)", len(rep.Valeurs))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_history_revealed' AND detail = 'Pare-feu · Clinique Nord'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	// Le technicien, sans le droit « Identifiants » : refusé.
	if w := reveler(h, fiche+"/history/reveal", eleve(t, d, c[marcNord.ID]), c[marcNord.ID]); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("technicien : %d", w.Code)
	}
}
