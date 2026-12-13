package docsite

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

const wifiPassword = "Bienvenue-2026!"

// elevate records an elevation for the session of qui and returns its
// token, as the revalidation box does.
func elevate(t *testing.T, d *app.Deps, qui string) string {
	t.Helper()
	token := "elevation-" + qui + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(token), store.HashJeton("session-"+qui), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return token
}

// revealWifi posts the reveal request of Wi-Fi path to h, with the
// elevation token in a header like RelaisElevation.fetch.
func revealWifi(h http.Handler, path, token, qui string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, nil)
	r.Header.Set("Accept", "application/json")
	if token != "" {
		r.Header.Set("X-Relais-Elevation", token)
	}
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: "session-" + qui})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// sealedWifiPassword returns the unsealed password of Wi-Fi id, "" if none.
func sealedWifiPassword(t *testing.T, d *app.Deps, id int) string {
	t.Helper()
	var b []byte
	if err := d.DB.QueryRow(`SELECT mdp FROM site_wifi WHERE id = ?`, id).Scan(&b); err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return ""
	}
	if strings.Contains(string(b), wifiPassword) {
		t.Fatal("password stored in clear")
	}
	plain, err := d.Cles.Ouvrir(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

// TestWifiPassword: the password is typed in the Wi-Fi window, stored
// sealed, never sent back in a page; empty keeps it, "Clear" removes it,
// an open Wi-Fi has none.
func TestWifiPassword(t *testing.T) {
	d, send := hub(t)
	f := url.Values{"ssid": {"Clinique-Invités"}, "securite": {"wpa2"}, "mdp": {wifiPassword}}
	if w := send("POST", "/sites/1/wifi/new", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", w.Code, w.Body)
	}
	if got := sealedWifiPassword(t, d, 1); got != wifiPassword {
		t.Fatalf("sealed password: %q", got)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_wifi WHERE identifiant_id IS NOT NULL`); n != 0 {
		t.Error("identifiant_id written")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, wifiPassword); n != 0 {
		t.Error("password in the journal")
	}
	for _, path := range []string{"/sites/1/networks", "/sites/1/wifi/1", "/sites/1/wifi/new"} {
		body := send("GET", path, nil, "marc").Body.String()
		if strings.Contains(body, wifiPassword) {
			t.Errorf("%s holds the password", path)
		}
		if strings.Contains(body, `name="identifiant"`) {
			t.Errorf("%s still offers a credential", path)
		}
	}
	// The edit window: an empty password field, "Clear" because one is set.
	body := send("GET", "/sites/1/wifi/1", nil, "marc").Body.String()
	for _, m := range []string{`<input class="in" type="password" name="mdp" autocomplete="new-password" placeholder="●●●●">`, `name="effacer_mdp" value="1"`} {
		if !strings.Contains(body, m) {
			t.Errorf("edit window without %q", m)
		}
	}

	// Empty: kept.
	f.Set("mdp", "")
	f.Set("ssid", "Clinique-Guests")
	if w := send("POST", "/sites/1/wifi/1", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d", w.Code)
	}
	if got := sealedWifiPassword(t, d, 1); got != wifiPassword {
		t.Errorf("empty field changed the password: %q", got)
	}
	// A new value replaces it.
	f.Set("mdp", "Autre-2027")
	send("POST", "/sites/1/wifi/1", f, "marc")
	if got := sealedWifiPassword(t, d, 1); got != "Autre-2027" {
		t.Errorf("replaced password: %q", got)
	}
	// "Clear" removes it.
	f.Set("mdp", "")
	f.Set("effacer_mdp", "1")
	send("POST", "/sites/1/wifi/1", f, "marc")
	if got := sealedWifiPassword(t, d, 1); got != "" {
		t.Errorf("cleared password: %q", got)
	}
	if body := send("GET", "/sites/1/wifi/1", nil, "marc").Body.String(); strings.Contains(body, `name="effacer_mdp"`) {
		t.Error("Clear offered without a password")
	}
	// Open security: no password, even if one is posted.
	f.Del("effacer_mdp")
	f.Set("mdp", wifiPassword)
	send("POST", "/sites/1/wifi/1", f, "marc")
	f.Set("securite", "ouvert")
	f.Set("mdp", "ignored")
	if w := send("POST", "/sites/1/wifi/1", f, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("open: %d", w.Code)
	}
	if got := sealedWifiPassword(t, d, 1); got != "" {
		t.Errorf("open Wi-Fi with a password: %q", got)
	}
}

// TestWifiPasswordReveal: the list shows the password masked; it is
// revealed like a credential's values, with the "View passwords" right,
// under elevation, logged without the value.
func TestWifiPasswordReveal(t *testing.T) {
	d, send := hub(t)
	for _, f := range []url.Values{
		{"ssid": {"Clinique-Invités"}, "securite": {"wpa2"}, "mdp": {wifiPassword}},
		{"ssid": {"Clinique-Public"}, "securite": {"ouvert"}},
	} {
		if w := send("POST", "/sites/1/wifi/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("creation: %d\n%s", w.Code, w.Body)
		}
	}
	const block = `data-reveler="/sites/1/wifi/1/reveal"`
	body := send("GET", "/sites/1/networks", nil, "marc").Body.String()
	for _, m := range []string{block, `data-valeur="mdp">●●●●<`, `src="/static/js/reveler.js"`} {
		if !strings.Contains(body, m) {
			t.Errorf("list without %q", m)
		}
	}
	if strings.Contains(body, "/sites/1/wifi/2/reveal") || strings.Contains(body, wifiPassword) {
		t.Error("open Wi-Fi revealable, or password in the page")
	}
	// Zoé does not have "View passwords": nothing to reveal.
	if body := send("GET", "/sites/1/networks", nil, "zoe").Body.String(); strings.Contains(body, "data-reveler") || strings.Contains(body, wifiPassword) {
		t.Error("reveal offered without the right")
	}

	mux := http.NewServeMux()
	Register(mux, d)
	h := auth.Middleware(d, mux)
	if w := revealWifi(h, "/sites/1/wifi/1/reveal", "", "marc"); w.Code != http.StatusForbidden {
		t.Errorf("without elevation: %d", w.Code)
	}
	w := revealWifi(h, "/sites/1/wifi/1/reveal", elevate(t, d, "marc"), "marc")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal: %d %q\n%s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	var rep struct{ Valeurs map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || rep.Valeurs["mdp"] != wifiPassword {
		t.Errorf("reveal: %v %s", err, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_wifi_revealed' AND detail = 'Clinique-Invités · Clinique Nord'`); n != 1 {
		t.Errorf("journal: %d reveal(s)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, wifiPassword); n != 0 {
		t.Error("password in the journal")
	}
	if w := revealWifi(h, "/sites/1/wifi/1/reveal", elevate(t, d, "zoe"), "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("without the right: %d", w.Code)
	}
	for _, path := range []string{"/sites/2/wifi/1/reveal", "/sites/1/wifi/2/reveal", "/sites/1/wifi/9/reveal"} {
		if w := revealWifi(h, path, elevate(t, d, "bruno"), "bruno"); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}
