package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// connexionNavigateur signs Lea in (password, no factor yet: the sessions
// below are set complete by hand) from adresse with user agent ua.
func connexionNavigateur(t *testing.T, h http.Handler, adresse, ua string) *http.Cookie {
	t.Helper()
	form := url.Values{"email": {"lea@example.test"}, "mot_de_passe": {mdpTest}}
	r := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	r.RemoteAddr = adresse + ":5000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("User-Agent", ua)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return cookieSession(t, w)
}

// TestSessionAttribuable: a session keeps the client's address, its
// user agent (bounded) and its last activity.
func TestSessionAttribuable(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	c := connexionNavigateur(t, h, "198.51.100.7", strings.Repeat("Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0 ", 20))
	var adresse, ua string
	var vu int64
	if err := d.DB.QueryRow(`SELECT client_address, user_agent, last_seen_at FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(c.Value)).
		Scan(&adresse, &ua, &vu); err != nil {
		t.Fatal(err)
	}
	if adresse != "198.51.100.7" || len(ua) > tailleUserAgent || !strings.HasPrefix(ua, "Mozilla/5.0") || time.Since(time.Unix(vu, 0)) > time.Minute {
		t.Fatalf("%q %q (%d) %d", adresse, ua, len(ua), vu)
	}
}

// TestSessionInactive: without activity for two hours, a session ends;
// the last activity is written at most once a minute.
func TestSessionInactive(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	c := connexionNavigateur(t, h, "198.51.100.7", "test")
	hash := store.HashJeton(c.Value)
	d.DB.Exec(`UPDATE sessions_web SET etat = 'ok', facteur = 'totp' WHERE jeton_hash = ?`, hash)
	lire := func() int64 {
		var vu int64
		d.DB.QueryRow(`SELECT last_seen_at FROM sessions_web WHERE jeton_hash = ?`, hash).Scan(&vu)
		return vu
	}
	ilYa := time.Now().Add(-30 * time.Second).Unix()
	d.DB.Exec(`UPDATE sessions_web SET last_seen_at = ? WHERE jeton_hash = ?`, ilYa, hash)
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("session active : %d", w.Code)
	}
	if lire() != ilYa {
		t.Fatal("activité écrite moins d'une minute après la précédente")
	}
	ilYa = time.Now().Add(-90 * time.Second).Unix()
	d.DB.Exec(`UPDATE sessions_web SET last_seen_at = ? WHERE jeton_hash = ?`, ilYa, hash)
	requete(h, "GET", "/devices", nil, c)
	if vu := lire(); time.Since(time.Unix(vu, 0)) > 5*time.Second {
		t.Fatalf("activité non écrite après une minute : %d", vu)
	}
	d.DB.Exec(`UPDATE sessions_web SET last_seen_at = ? WHERE jeton_hash = ?`, time.Now().Add(-dureeInactivite-time.Second).Unix(), hash)
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("session inactive : %d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestWebSocketCompteCommeActivite: an open WebSocket keeps its session
// active.
func TestWebSocketCompteCommeActivite(t *testing.T) {
	avant := pasActiviteWS
	pasActiviteWS = 10 * time.Millisecond
	t.Cleanup(func() { pasActiviteWS = avant })
	d := apptest.Deps(t)
	ouvert, fermer := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	Monter(mux, d)
	mux.HandleFunc("GET /ws/test", func(w http.ResponseWriter, r *http.Request) {
		close(ouvert)
		<-fermer
	})
	h := Middleware(d, mux)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	c := connexionNavigateur(t, h, "198.51.100.7", "test")
	hash := store.HashJeton(c.Value)
	d.DB.Exec(`UPDATE sessions_web SET etat = 'ok', facteur = 'totp' WHERE jeton_hash = ?`, hash)
	fini := make(chan struct{})
	go func() {
		defer close(fini)
		r := httptest.NewRequest("GET", "/ws/test", nil)
		r.RemoteAddr = "198.51.100.7:5000"
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.AddCookie(c)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	<-ouvert
	vieux := time.Now().Add(-3 * time.Hour).Unix()
	d.DB.Exec(`UPDATE sessions_web SET last_seen_at = ? WHERE jeton_hash = ?`, vieux, hash)
	limite := time.Now().Add(5 * time.Second)
	for {
		var vu int64
		d.DB.QueryRow(`SELECT last_seen_at FROM sessions_web WHERE jeton_hash = ?`, hash).Scan(&vu)
		if vu > vieux {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("WebSocket ouvert sans activité")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(fermer)
	<-fini
}

// ouvrirWSTest serves /ws/test through the middleware and opens it with
// cookie c; the returned channel closes when the handler returns, which it
// does when its request's context ends.
func ouvrirWSTest(t *testing.T, h http.Handler, ouvert <-chan struct{}, c *http.Cookie) <-chan struct{} {
	t.Helper()
	fini := make(chan struct{})
	go func() {
		defer close(fini)
		r := httptest.NewRequest("GET", "/ws/test", nil)
		r.RemoteAddr = "198.51.100.7:5000"
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.AddCookie(c)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	select {
	case <-ouvert:
	case <-fini:
		t.Fatal("WebSocket refusé")
	}
	return fini
}

// TestWebSocketFermeAvecSaSession: a session closed from My account ›
// Security ends its WebSockets at once; a session that ends otherwise (12
// hours, password reset) ends them within a tick of activity.
func TestWebSocketFermeAvecSaSession(t *testing.T) {
	d := apptest.Deps(t)
	ouvert := make(chan struct{}, 4)
	mux := http.NewServeMux()
	Monter(mux, d)
	mux.HandleFunc("GET /ws/test", func(w http.ResponseWriter, r *http.Request) {
		ouvert <- struct{}{}
		<-r.Context().Done()
	})
	h := Middleware(d, mux)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	ici := connexionNavigateur(t, h, "198.51.100.7", "test")
	ailleurs := connexionNavigateur(t, h, "203.0.113.9", "test")
	d.DB.Exec(`UPDATE sessions_web SET etat = 'ok', facteur = 'totp' WHERE utilisateur_id = ?`, id)

	fini := ouvrirWSTest(t, h, ouvert, ailleurs)
	var rowid int64
	d.DB.QueryRow(`SELECT rowid FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(ailleurs.Value)).Scan(&rowid)
	if w := requete(h, "POST", "/profile/security/sessions/"+strconv.FormatInt(rowid, 10)+"/close", url.Values{}, ici); w.Code != http.StatusSeeOther {
		t.Fatalf("fermer une session : %d", w.Code)
	}
	select {
	case <-fini:
	case <-time.After(2 * time.Second):
		t.Fatal("WebSocket d'une session fermée encore ouvert")
	}

	avant := pasActiviteWS
	pasActiviteWS = 10 * time.Millisecond
	t.Cleanup(func() { pasActiviteWS = avant })
	fini = ouvrirWSTest(t, h, ouvert, ici)
	d.DB.Exec(`UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ?`, time.Now().Unix(), store.HashJeton(ici.Value))
	select {
	case <-fini:
	case <-time.After(2 * time.Second):
		t.Fatal("WebSocket d'une session expirée encore ouvert")
	}
}

// TestSessionsListeesEtFermees: Mon compte › Sécurité lists the open
// sessions of the account, the current one marked; one closes, or all
// the others; never another account's.
func TestSessionsListeesEtFermees(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	creerUtilisateur(t, d, "marc@example.test", mdpTest, "technicien", true)
	ici := connexionNavigateur(t, h, "198.51.100.7", "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0")
	ailleurs := connexionNavigateur(t, h, "203.0.113.9", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1")
	troisieme := connexionNavigateur(t, h, "192.0.2.44", "curl/8.0")
	d.DB.Exec(`UPDATE sessions_web SET etat = 'ok', facteur = 'totp' WHERE utilisateur_id = ?`, id)
	marc := cookieSession(t, requete(h, "POST", "/login", url.Values{"email": {"marc@example.test"}, "mot_de_passe": {mdpTest}}))

	corps := requete(h, "GET", "/account/security", nil, ici).Body.String()
	for _, veut := range []string{"198.51.100.7", "203.0.113.9", "Firefox · Linux", "Safari · iOS", "data-session-courante"} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}
	var idAilleurs, idMarc int64
	d.DB.QueryRow(`SELECT rowid FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(ailleurs.Value)).Scan(&idAilleurs)
	d.DB.QueryRow(`SELECT rowid FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(marc.Value)).Scan(&idMarc)

	// Another account's session: untouched.
	requete(h, "POST", "/profile/security/sessions/"+strconv.FormatInt(idMarc, 10)+"/close", url.Values{}, ici)
	if w := requete(h, "GET", "/account/security", nil, marc); w.Code == http.StatusSeeOther && w.Header().Get("Location") == "/login" {
		t.Fatal("session d'un autre compte fermée")
	}
	if w := requete(h, "POST", "/profile/security/sessions/"+strconv.FormatInt(idAilleurs, 10)+"/close", url.Values{}, ici); w.Code != http.StatusSeeOther {
		t.Fatalf("fermer une session : %d", w.Code)
	}
	if w := requete(h, "GET", "/devices", nil, ailleurs); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("session fermée encore valide : %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/security/sessions/close-others", url.Values{}, ici); w.Code != http.StatusSeeOther {
		t.Fatalf("fermer les autres : %d", w.Code)
	}
	if w := requete(h, "GET", "/devices", nil, troisieme); w.Code != http.StatusSeeOther {
		t.Fatalf("troisième session encore valide : %d", w.Code)
	}
	if w := requete(h, "GET", "/devices", nil, ici); w.Code != http.StatusOK {
		t.Fatalf("session courante fermée : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action IN ('journal.session_closed', 'journal.sessions_closed_others') AND acteur_id = ?`, id).Scan(&n)
	if n != 2 {
		t.Fatalf("%d lignes de journal", n)
	}
}

func TestResumeNavigateur(t *testing.T) {
	for ua, veut := range map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0": "Edge · Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":         "Chrome · macOS",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36":                  "Chrome · Android",
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                                        "Firefox · Linux",
		"": "—",
	} {
		if got := resumeNavigateur(ua); got != veut {
			t.Errorf("%q : %q, %q attendu", ua, got, veut)
		}
	}
}

// TestTwoFactorResetEndsWebSockets: resetting an account's second factor
// ends at once the WebSockets of its sessions.
func TestTwoFactorResetEndsWebSockets(t *testing.T) {
	d := apptest.Deps(t)
	ouvert := make(chan struct{}, 4)
	mux := http.NewServeMux()
	Monter(mux, d)
	mux.HandleFunc("GET /ws/test", func(w http.ResponseWriter, r *http.Request) {
		ouvert <- struct{}{}
		<-r.Context().Done()
	})
	h := Middleware(d, mux)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	c := connexionNavigateur(t, h, "198.51.100.7", "test")
	d.DB.Exec(`UPDATE sessions_web SET etat = 'ok', facteur = 'totp' WHERE utilisateur_id = ?`, id)
	fini := ouvrirWSTest(t, h, ouvert, c)
	if err := ReinitialiserDeuxFA(context.Background(), d, "lea@example.test", "console"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fini:
	case <-time.After(2 * time.Second):
		t.Fatal("WebSocket of a reset account still open")
	}
}
