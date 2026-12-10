package utilisateurs

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/store"
)

// TestAPIKeyGoMode: the key's owner turns Go mode on (under elevation,
// for a chosen duration) and off from the API keys card; nobody else
// can; both are journaled.
func TestAPIKeyGoMode(t *testing.T) {
	d, h := hub(t)
	accorderClesAPI(t, d)
	id, c := technicien(t, d, "Lea")
	res, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Laptop', 'h1', 1)`, id)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := res.LastInsertId()
	on, off := "/profile/api-keys/"+itoa(key)+"/go", "/profile/api-keys/"+itoa(key)+"/go/off"
	goUntil := func() int64 {
		return entier(t, d, `SELECT IFNULL(go_until, 0) FROM cles_api WHERE id = ?`, key)
	}

	el := eleve(t, d, c)
	page := requete(h, "GET", "/account/field", nil, c).Body.String()
	if !strings.Contains(page, `action="`+on+`" data-elevation`) || !strings.Contains(page, `<option value="8" selected>`) || strings.Contains(page, off) {
		t.Fatalf("Go mode control:\n%s", page)
	}
	if w := requete(h, "POST", on, url.Values{"duration": {"4"}}, c); w.Code != http.StatusForbidden || goUntil() != 0 {
		t.Fatalf("without elevation: %d, go_until %d", w.Code, goUntil())
	}
	if w := requete(h, "POST", on, url.Values{"duration": {"3"}, "elevation": {el}}, c); w.Code != http.StatusBadRequest || goUntil() != 0 {
		t.Fatalf("3 h: %d", w.Code)
	}
	if w := requete(h, "POST", on, url.Values{"duration": {"4"}, "elevation": {el}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("on: %d", w.Code)
	}
	if u := goUntil(); u < time.Now().Add(4*time.Hour-time.Minute).Unix() || u > time.Now().Add(4*time.Hour).Unix() {
		t.Fatalf("go_until %d", u)
	}
	page = requete(h, "GET", "/account/field", nil, c).Body.String()
	if !strings.Contains(page, `action="`+off+`"`) || strings.Contains(page, `action="`+on+`"`) {
		t.Fatalf("Go mode on, page:\n%s", page)
	}

	// Another account: not found, nothing changes.
	_, marc := technicien(t, d, "Marc")
	if w := requete(h, "POST", off, url.Values{}, marc); w.Code != http.StatusNotFound || goUntil() == 0 {
		t.Fatalf("off by another: %d", w.Code)
	}
	if w := requete(h, "POST", on, url.Values{"duration": {"24"}, "elevation": {eleve(t, d, marc)}}, marc); w.Code != http.StatusNotFound {
		t.Fatalf("on by another: %d", w.Code)
	}

	if w := requete(h, "POST", off, url.Values{}, c); w.Code != http.StatusSeeOther || goUntil() != 0 {
		t.Fatalf("off: %d, go_until %d", w.Code, goUntil())
	}
	for _, action := range []string{"journal.api_key_go_on", "journal.api_key_go_off"} {
		if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = ? AND acteur_id = ? AND instr(detail, 'Laptop') > 0`, action, id); n != 1 {
			t.Errorf("%s: %d entries", action, n)
		}
	}

	// A revoked key cannot be turned on.
	d.DB.Exec(`UPDATE cles_api SET revoque_le = 1 WHERE id = ?`, key)
	if w := requete(h, "POST", on, url.Values{"elevation": {el}}, c); w.Code != http.StatusNotFound || goUntil() != 0 {
		t.Fatalf("revoked: %d", w.Code)
	}
}

// TestAPIKeyGoModePasskey: a session opened with a passkey needs nothing
// more; without the API keys right, nothing.
func TestAPIKeyGoModePasskey(t *testing.T) {
	d, h := hub(t)
	accorderClesAPI(t, d)
	id, _ := technicien(t, d, "Lea")
	token := "passkey-session"
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'passkey')`,
		store.HashJeton(token), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	c := &http.Cookie{Name: "relais_session", Value: token}
	res, _ := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Laptop', 'h1', 1)`, id)
	key, _ := res.LastInsertId()
	if w := requete(h, "POST", "/profile/api-keys/"+itoa(key)+"/go", url.Values{}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("passkey: %d", w.Code)
	}
	if u := entier(t, d, `SELECT go_until FROM cles_api WHERE id = ?`, key); u < time.Now().Add(8*time.Hour-time.Minute).Unix() {
		t.Fatalf("default duration: go_until %d", u)
	}
	d.DB.Exec(`UPDATE groupe_droits SET retire_le = 1 WHERE droit = 'api.cles'`)
	if w := requete(h, "POST", "/profile/api-keys/"+itoa(key)+"/go/off", url.Values{}, c); w.Code != http.StatusForbidden {
		t.Fatalf("without the right: %d", w.Code)
	}
}
