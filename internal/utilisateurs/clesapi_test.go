package utilisateurs

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
)

var cleAPIAffichee = regexp.MustCompile(`data-cle-api style="overflow-wrap:anywhere">(rls_[A-Za-z0-9_-]+)</code>`)

// accorderClesAPI donne le droit des clés d'API au groupe Technicien.
func accorderClesAPI(t *testing.T, d *app.Deps) {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (?, ?, 0)`, droits.GroupeTechnicien, droits.APICles); err != nil {
		t.Fatal(err)
	}
}

// TestClesAPISansDroit : le groupe Technicien livré n'a pas le droit ;
// ni section au profil, ni création.
func TestClesAPISansDroit(t *testing.T) {
	d, h := hub(t)
	id, c := technicien(t, d, "Lea")
	if corps := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(corps, "/profile/api-keys") {
		t.Fatal("section des clés d'API sans le droit")
	}
	if w := requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Poste"}, "elevation": {eleve(t, d, c)}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("création sans le droit : statut %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ?`, id); n != 0 {
		t.Fatal("clé créée sans le droit")
	}
}

// TestClesAPIProfil : création sous élévation, secret montré une fois et
// stocké haché, plusieurs clés nommées, révocation, journal.
func TestClesAPIProfil(t *testing.T) {
	d, h := hub(t)
	accorderClesAPI(t, d)
	id, c := technicien(t, d, "Lea")
	d.Cfg.URLPublique = "https://relais.example.com"
	el := eleve(t, d, c)

	corps := requete(h, "GET", "/account/field", nil, c).Body.String()
	if !strings.Contains(corps, `action="/profile/api-keys" data-elevation`) || !strings.Contains(corps, "https://relais.example.com/mcp") {
		t.Fatal("section des clés d'API absente")
	}
	if w := requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Poste"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("création sans élévation : statut %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"  "}, "elevation": {el}}, c); w.Code != http.StatusBadRequest {
		t.Fatalf("nom vide : statut %d", w.Code)
	}

	// Created, then shown once in a dialog on the next page view only.
	if w := requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Poste de Léa"}, "elevation": {el}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("statut %d", w.Code)
	}
	w := requete(h, "GET", "/account/field", nil, c)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `<dialog class="dlg" id="cle-api" data-fenetre open><form method="dialog">`) {
		t.Fatalf("fenêtre de la clé absente, Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	m := cleAPIAffichee.FindStringSubmatch(w.Body.String())
	if again := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(again, "rls_") {
		t.Fatal("clé encore affichée au rechargement")
	}
	if m == nil || len(m[1]) < 4+43 {
		t.Fatalf("clé non affichée : %v", m)
	}
	cle := m[1]
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ? AND nom = 'Poste de Léa' AND hash = ? AND revoque_le IS NULL`, id, store.HashJeton(cle)); n != 1 {
		t.Fatal("clé non stockée hachée")
	}
	corps = requete(h, "GET", "/account/field", nil, c).Body.String()
	if strings.Contains(corps, cle) || strings.Contains(corps, "data-cle-api") || !strings.Contains(corps, "Poste de Léa") {
		t.Fatal("clé réaffichée, ou absente de la liste")
	}

	// Une seconde clé ne révoque pas la première.
	requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Portable"}, "elevation": {el}}, c)
	if m2 := cleAPIAffichee.FindStringSubmatch(requete(h, "GET", "/account/field", nil, c).Body.String()); m2 == nil || m2[1] == cle {
		t.Fatal("seconde clé non tirée")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ? AND revoque_le IS NULL`, id); n != 2 {
		t.Fatalf("%d clés en cours", n)
	}

	// La clé d'un autre ne se révoque pas d'ici.
	_, ca := technicien(t, d, "Marc")
	cleID := entier(t, d, `SELECT id FROM cles_api WHERE hash = ?`, store.HashJeton(cle))
	if w := requete(h, "POST", "/profile/api-keys/"+itoa(cleID)+"/revoke", url.Values{}, ca); w.Code != http.StatusNotFound {
		t.Fatalf("révocation par un autre : statut %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/api-keys/"+itoa(cleID)+"/revoke", url.Values{}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("révocation : statut %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE id = ? AND revoque_le IS NOT NULL`, cleID); n != 1 {
		t.Fatal("clé non révoquée")
	}
	if corps := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(corps, "Poste de Léa") || !strings.Contains(corps, "Portable") {
		t.Fatal("liste après révocation")
	}
	for _, action := range []string{"journal.api_key_created", "journal.api_key_revoked"} {
		if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = ? AND acteur_id = ?`, action, id); n == 0 {
			t.Errorf("journal sans %s", action)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, cle); n != 0 {
		t.Fatal("secret de la clé au journal")
	}
}

// TestDesactiverRevoqueClesAPI : un compte désactivé perd ses clés, qui
// ne reviennent pas à la réactivation.
func TestDesactiverRevoqueClesAPI(t *testing.T) {
	d, h := hub(t)
	accorderClesAPI(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	id, c := technicien(t, d, "Lea")
	requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Poste"}, "elevation": {eleve(t, d, c)}}, c)
	if m := cleAPIAffichee.FindStringSubmatch(requete(h, "GET", "/account/field", nil, c).Body.String()); m == nil {
		t.Fatal("clé non affichée")
	}
	for _, action := range []string{"disable", "enable"} {
		if w := requete(h, "POST", "/users/"+itoa(id)+"/"+action, url.Values{}, admin); w.Code != http.StatusOK {
			t.Fatalf("%s : %d", action, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ? AND revoque_le IS NULL`, id); n != 0 {
		t.Fatal("clé encore en cours après désactivation")
	}
}
