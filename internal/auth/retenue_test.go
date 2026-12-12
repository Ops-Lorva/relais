package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// remonter mounts authentication again on d, as a restarted hub would:
// nothing kept in memory.
func remonter(d *app.Deps) http.Handler {
	mux := http.NewServeMux()
	Monter(mux, d)
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("parc")) })
	return Middleware(d, mux)
}

// connexionDepuis posts email and mdp to /login from address adresse.
func connexionDepuis(h http.Handler, adresse, email, mdp string) *httptest.ResponseRecorder {
	form := url.Values{"email": {email}, "mot_de_passe": {mdp}}
	r := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	r.RemoteAddr = adresse + ":5000"
	r.Header.Set("Accept-Language", "fr")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func refuse(t *testing.T, w *httptest.ResponseRecorder, quoi string) {
	t.Helper()
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Identifiants refusés") {
		t.Fatalf("%s : %d", quoi, w.Code)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "relais_session" && c.Value != "" {
			t.Fatalf("%s : cookie posé", quoi)
		}
	}
}

// TestMotDePasseRetenuParCompte: failed passwords on one account, each
// from another address, hold that account back: five failures, then a
// delay that doubles up to 15 minutes, with the answer of a wrong
// password. A restart does not clear it; a success does. An address that
// signed in to the account before is not held back.
func TestMotDePasseRetenuParCompte(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	creerUtilisateur(t, d, "marc@example.test", mdpTest, "technicien", true)
	// Lea signed in from 192.0.2.200 last week.
	if w := connexionDepuis(h, "192.0.2.200", "lea@example.test", mdpTest); w.Code != http.StatusSeeOther {
		t.Fatalf("connexion connue : %d", w.Code)
	}
	ip := 0
	autre := func() string { ip++; return fmt.Sprintf("198.51.100.%d", ip) }
	for i := 1; i <= 5; i++ {
		refuse(t, connexionDepuis(h, autre(), "lea@example.test", "faux"), fmt.Sprintf("échec %d", i))
	}
	refuse(t, connexionDepuis(h, autre(), "lea@example.test", mdpTest), "bon mot de passe retenu")
	h = remonter(d)
	refuse(t, connexionDepuis(h, autre(), "lea@example.test", mdpTest), "retenu après redémarrage")
	if w := connexionDepuis(h, autre(), "marc@example.test", mdpTest); w.Code != http.StatusSeeOther {
		t.Fatalf("autre compte : %d", w.Code)
	}
	if w := connexionDepuis(h, "192.0.2.200", "lea@example.test", mdpTest); w.Code != http.StatusSeeOther {
		t.Fatalf("adresse connue : %d", w.Code)
	}
	// The known address's success clears the account.
	refuse(t, connexionDepuis(h, autre(), "lea@example.test", "faux"), "échec après réussite")
	if w := connexionDepuis(h, autre(), "lea@example.test", mdpTest); w.Code != http.StatusSeeOther {
		t.Fatalf("après réussite : %d", w.Code)
	}

	// Ten more failures: the delay doubles from one minute and stops at
	// fifteen.
	for i := 1; i <= 10; i++ {
		avancer(t, 16*time.Minute)
		refuse(t, connexionDepuis(h, autre(), "lea@example.test", "faux"), fmt.Sprintf("échec %d", i))
	}
	var jusqua int64
	if err := d.DB.QueryRow(`SELECT locked_until FROM auth_throttles WHERE kind = 'password'`).Scan(&jusqua); err != nil {
		t.Fatal(err)
	}
	if reste := time.Unix(jusqua, 0).Sub(horloge()); reste < 14*time.Minute || reste > 15*time.Minute {
		t.Fatalf("délai %v", reste)
	}
	avancer(t, 15*time.Minute+time.Second)
	if w := connexionDepuis(h, autre(), "lea@example.test", mdpTest); w.Code != http.StatusSeeOther {
		t.Fatalf("après le délai : %d", w.Code)
	}
}

// TestDeuxFABloqueApresRedemarrage: the second-factor lockout of an
// account survives a restart of the hub.
func TestDeuxFABloqueApresRedemarrage(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	secret := totpPour(t, d, id)
	_, c := connecterMdp(t, h, "lea@example.test")
	for i := 1; i <= 5; i++ {
		if w := requete(h, "POST", "/login/verify", url.Values{"code": {"000000"}}, c); w.Code != http.StatusOK {
			t.Fatalf("échec %d : %d", i, w.Code)
		}
	}
	h = remonter(d)
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c); w.Code != http.StatusTooManyRequests {
		t.Fatalf("bon code après redémarrage : %d", w.Code)
	}
	avancer(t, 15*time.Minute)
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("après le blocage : %d", w.Code)
	}
}

// TestPurgeRetenues: only the rows of the past are purged.
func TestPurgeRetenues(t *testing.T) {
	d, _ := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	now := time.Now()
	for _, q := range []struct {
		kind            string
		locked, updated int64
	}{
		{"password", now.Add(-time.Hour).Unix(), now.Add(-25 * time.Hour).Unix()},
		{"second_factor", now.Add(time.Minute).Unix(), now.Add(-25 * time.Hour).Unix()},
	} {
		if _, err := d.DB.Exec(`INSERT INTO auth_throttles (user_id, kind, failures, locked_until, updated_at) VALUES (?, ?, 3, ?, ?)`,
			id, q.kind, q.locked, q.updated); err != nil {
			t.Fatal(err)
		}
	}
	n, err := PurgerRetenues(context.Background(), d, now)
	if err != nil || n != 1 {
		t.Fatalf("purge : %d %v", n, err)
	}
	var reste string
	d.DB.QueryRow(`SELECT kind FROM auth_throttles`).Scan(&reste)
	if reste != "second_factor" {
		t.Fatalf("reste %q", reste)
	}
}
