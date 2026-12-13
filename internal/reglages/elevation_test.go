package reglages

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestElevationParDefaut: a hub that set nothing keeps 15 min, offered in
// the Hub card among the fixed choices.
func TestElevationParDefaut(t *testing.T) {
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	auth.FixerDureeElevation(time.Hour)
	_, mux := hub(t)
	if auth.DureeElevation() != 15*time.Minute {
		t.Fatalf("défaut : %v", auth.DureeElevation())
	}
	corps := lirePage(mux, admin).Body.String()
	for _, m := range []string{
		`action="/settings/elevation" data-elevation`, `<label for="f-elevation_duree">Confirmation d&#39;identité</label>`,
		`<option value="15" selected>15 min</option>`, `<option value="30">30 min</option>`,
		`<option value="60">1 h</option>`, `<option value="240">4 h</option>`, `<option value="0">Désactivée</option>`,
	} {
		if !strings.Contains(corps, m) {
			t.Errorf("page sans %q", m)
		}
	}
}

// TestElevationReglee: the setting, under strict elevation, applies at once,
// is logged, and is read back at the next start.
func TestElevationReglee(t *testing.T) {
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	d, h, c := hubComplet(t)
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"60"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	jeton := eleve(t, d, c)
	for _, v := range []string{"45", "", "-1", "15000", "1h"} {
		if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {v}, "elevation": {jeton}}, c); w.Code != http.StatusBadRequest {
			t.Fatalf("valeur %q : %d", v, w.Code)
		}
	}
	if auth.DureeElevation() != 15*time.Minute {
		t.Fatalf("après refus : %v", auth.DureeElevation())
	}
	if _, ok := actionsJournal(t, d)["settings.audit.elevation"]; ok {
		t.Fatal("refus journalisé")
	}
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"60"}, "elevation": {jeton}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("1 h : %d\n%s", w.Code, w.Body)
	}
	if auth.DureeElevation() != time.Hour {
		t.Fatalf("après 1 h : %v", auth.DureeElevation())
	}
	var detail string
	if err := d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'settings.audit.elevation'`).Scan(&detail); err != nil || detail != "60" {
		t.Fatalf("journal : %q %v", detail, err)
	}
	if !strings.Contains(envoyer(h, "GET", "/settings/devices", nil, c).Body.String(), `<option value="60" selected>1 h</option>`) {
		t.Error("1 h non affichée")
	}
	// The boxes' settings do not move: nothing to push.
	if courants(t, d).Version != 1 {
		t.Errorf("version des réglages : %d", courants(t, d).Version)
	}
	auth.FixerDureeElevation(auth.DureeElevationDefaut)
	mux(t, d)
	if auth.DureeElevation() != time.Hour {
		t.Fatalf("relu au démarrage : %v", auth.DureeElevation())
	}
}

// TestElevationCoupeeResteProtegee: switched off, changing the setting still
// asks for the second factor; switching it off is logged.
func TestElevationCoupeeResteProtegee(t *testing.T) {
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	d, h, c := hubComplet(t)
	jeton := eleve(t, d, c)
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"0"}, "elevation": {jeton}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("désactivation : %d\n%s", w.Code, w.Body)
	}
	if auth.DureeElevation() != 0 {
		t.Fatalf("désactivée : %v", auth.DureeElevation())
	}
	var detail string
	if err := d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'settings.audit.elevation'`).Scan(&detail); err != nil || detail != "0" {
		t.Fatalf("journal : %q %v", detail, err)
	}
	// Other actions under elevation pass without a token.
	if w := envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"0"}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("Wi‑Fi sans jeton, désactivée : %d", w.Code)
	}
	// This setting does not.
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"15"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("réglage sans jeton, désactivée : %d", w.Code)
	}
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"15"}, "elevation": {"jeton-sans-code"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("réglage, jeton inconnu : %d", w.Code)
	}
	if auth.DureeElevation() != 0 {
		t.Fatalf("changée sans élévation : %v", auth.DureeElevation())
	}
	// A token older than 15 min does not count, whatever the setting.
	vieux := store.HashJeton("vieux-" + c.Value)
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(vieux), store.HashJeton(c.Value), time.Now().Add(-20*time.Minute).Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := envoyer(h, "POST", "/settings/elevation", url.Values{"elevation_duree": {"15"}, "elevation": {vieux}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("réglage, jeton de 20 min : %d", w.Code)
	}
}

// TestElevationSansDroit: an account without the settings right changes
// nothing.
func TestElevationSansDroit(t *testing.T) {
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	d, mux := hub(t)
	if w := poster(mux, "/settings/elevation", url.Values{"elevation_duree": {"0"}}, tech); w.Code != http.StatusForbidden {
		t.Fatalf("technicien : %d", w.Code)
	}
	if auth.DureeElevation() != 15*time.Minute {
		t.Fatalf("changée : %v", auth.DureeElevation())
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle = 'elevation_duree'`).Scan(&n)
	if n != 0 {
		t.Fatal("écrite")
	}
}
