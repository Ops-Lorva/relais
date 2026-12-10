package utilisateurs

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// technicien creates an active account in a complete session, without
// going through Creer, and returns its id and its cookie.
func technicien(t *testing.T, d *app.Deps, nom string) (int64, *http.Cookie) {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES (?, ?, 'technicien', '!', ?)`,
		strings.ToLower(nom)+"@exemple.fr", nom, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	jeton := store.HashJeton("pin-" + nom)
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return id, &http.Cookie{Name: "relais_session", Value: jeton}
}

// eleve returns a valid elevation token for the cookie's session.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := store.HashJeton("elevation-" + c.Value)
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

var pinAffiche = regexp.MustCompile(`<code class="mono" data-pin>(\d+)</code>`)

func TestPINSansElevation(t *testing.T) {
	d, h := hub(t)
	id, c := technicien(t, d, "Lea")
	for chemin, form := range map[string]url.Values{
		"/profile/pin":        {},
		"/profile/pin/choose": {"pin": {"48291537"}, "confirmation": {"48291537"}},
	} {
		if w := requete(h, "POST", chemin, form, c); w.Code != http.StatusForbidden {
			t.Fatalf("%s : statut %d", chemin, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, id); n != 0 {
		t.Fatal("PIN enregistré sans élévation")
	}
}

func TestPINTireAfficheUneFois(t *testing.T) {
	d, h := hub(t)
	id, c := technicien(t, d, "Lea")
	w := requete(h, "POST", "/profile/pin", url.Values{"elevation": {eleve(t, d, c)}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	m := pinAffiche.FindStringSubmatch(w.Body.String())
	if m == nil || len(m[1]) != 8 {
		t.Fatalf("PIN non affiché : %v", m)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, id); n != 1 {
		t.Fatal("PIN non enregistré")
	}
	w = requete(h, "GET", "/account/field", nil, c)
	if corps := w.Body.String(); strings.Contains(corps, m[1]) || strings.Contains(corps, "data-pin") {
		t.Fatal("PIN réaffiché")
	}
	if !strings.Contains(w.Body.String(), "Défini le") {
		t.Fatal("état du PIN absent")
	}
}

func TestPINChoisi(t *testing.T) {
	d, h := hub(t)
	id, c := technicien(t, d, "Lea")
	w := requete(h, "GET", "/account/field", nil, c)
	if !strings.Contains(w.Body.String(), "Non défini") {
		t.Fatal("état initial absent")
	}
	w = requete(h, "POST", "/profile/pin/choose", url.Values{"pin": {"48291537"}, "confirmation": {"48291537"}, "elevation": {eleve(t, d, c)}}, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "PIN enregistré") {
		t.Fatalf("statut %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "48291537") {
		t.Fatal("PIN choisi réaffiché")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, id); n != 1 {
		t.Fatal("PIN non enregistré")
	}
}

func TestPINChoisiTrivial(t *testing.T) {
	d, h := hub(t)
	id, c := technicien(t, d, "Lea")
	jeton := eleve(t, d, c)
	for _, cas := range []struct{ pin, confirmation, message string }{
		{"12345678", "12345678", "PIN trop simple"},
		{"12345", "12345", "Le PIN fait 8 à 12 chiffres"},
		{"48a91537", "48a91537", "Le PIN fait 8 à 12 chiffres"},
		{"482915", "482915", "Le PIN fait 8 à 12 chiffres"}, // old format (E1)
		{"48291537", "48291538", "Les deux saisies diffèrent"},
	} {
		w := requete(h, "POST", "/profile/pin/choose", url.Values{"pin": {cas.pin}, "confirmation": {cas.confirmation}, "elevation": {jeton}}, c)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), cas.message) {
			t.Fatalf("%s : statut %d", cas.pin, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, id); n != 0 {
		t.Fatal("PIN refusé enregistré")
	}
}

func TestMemePINQuUnCollegue(t *testing.T) {
	d, h := hub(t)
	_, lea := technicien(t, d, "Lea")
	_, marc := technicien(t, d, "Marc")
	requete(h, "POST", "/profile/pin/choose", url.Values{"pin": {"48291537"}, "confirmation": {"48291537"}, "elevation": {eleve(t, d, lea)}}, lea)
	w := requete(h, "POST", "/profile/pin/choose", url.Values{"pin": {"48291537"}, "confirmation": {"48291537"}, "elevation": {eleve(t, d, marc)}}, marc)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "PIN enregistré") {
		t.Fatalf("statut %d", w.Code)
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "pris") {
		t.Fatal("le hub révèle un PIN partagé")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE pin_empreinte IS NOT NULL`); n != 2 {
		t.Fatalf("%d PIN", n)
	}
}

func TestIdentifiantPris(t *testing.T) {
	d, h := hub(t)
	_, lea := technicien(t, d, "Lea")
	idMarc, marc := technicien(t, d, "Marc")
	w := requete(h, "GET", "/account/field", nil, lea)
	if !strings.Contains(w.Body.String(), `value="lea"`) {
		t.Fatal("identifiant par défaut absent")
	}
	w = requete(h, "POST", "/profile/identifier", url.Values{"identifiant": {"Lea"}}, marc)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Identifiant déjà pris") {
		t.Fatalf("pris : statut %d", w.Code)
	}
	w = requete(h, "POST", "/profile/identifier", url.Values{"identifiant": {"a b"}}, marc)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Identifiant invalide") {
		t.Fatalf("invalide : statut %d", w.Code)
	}
	w = requete(h, "POST", "/profile/identifier", url.Values{"identifiant": {"m.durand"}}, marc)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="m.durand"`) {
		t.Fatalf("changé : statut %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.identifier_changed' AND acteur_id = ? AND detail = 'm.durand'`, idMarc); n != 1 {
		t.Fatalf("journal : %d", n)
	}
}
