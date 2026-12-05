package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// elever demande un jeton d'élévation par un code TOTP et le rend.
func elever(t *testing.T, h http.Handler, c *http.Cookie, secret string) string {
	t.Helper()
	r := httptest.NewRequest("POST", "/auth/elevate", strings.NewReader(url.Values{"code": {codeSuivant(t, secret)}}.Encode()))
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var j struct {
		Jeton  string `json:"jeton"`
		Expire int64  `json:"expire"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.Jeton == "" {
		t.Fatalf("élévation : %d %s", w.Code, w.Body.String())
	}
	if d := time.Unix(j.Expire, 0).Sub(horloge()); d < 14*time.Minute || d > 15*time.Minute {
		t.Fatalf("expiration dans %v", d)
	}
	return j.Jeton
}

func TestElevationExigee(t *testing.T) {
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	w := websocket(h, "/ws/terminal?device=1&port=console1", c)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"elevation":"requise"`) {
		t.Fatalf("sans jeton : %d %s", w.Code, w.Body.String())
	}
	// Une page HTML propose la revalidation.
	r := httptest.NewRequest("POST", "/profile/security/recovery-codes", nil)
	r.Header.Set("Accept", "text/html,application/xhtml+xml")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "data-elevation-requise") {
		t.Fatalf("sans jeton (HTML) : %d %s", w.Code, w.Body.String())
	}
	// Un mauvais code ne donne rien.
	if w := requete(h, "POST", "/auth/elevate", url.Values{"code": {"000000"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("mauvais code : %d", w.Code)
	}
	jeton := elever(t, h, c, secret)
	// Jamais par l'adresse : journaux, historique, Referer.
	if w := websocket(h, "/ws/terminal?device=1&port=console1&elevation="+jeton, c); w.Code != http.StatusForbidden {
		t.Fatalf("jeton dans l'adresse accepté : %d", w.Code)
	}
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, jeton); w.Code != http.StatusOK || w.Body.String() != "terminal" {
		t.Fatalf("sous-protocole : %d %s", w.Code, w.Body.String())
	}
	// Champ d'un formulaire : accepté.
	if w := requete(h, "POST", "/profile/security/recovery-codes", url.Values{"elevation": {jeton}}, c); w.Code == http.StatusForbidden {
		t.Fatalf("champ de formulaire : %d", w.Code)
	}
	r = httptest.NewRequest("GET", "/ws/terminal?device=1&port=console1", nil)
	r.Header.Set("X-Relais-Elevation", jeton)
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("en-tête : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM elevations WHERE jeton_hash = ?`, jeton).Scan(&n)
	if n != 0 {
		t.Fatal("jeton d'élévation stocké en clair")
	}
}

func TestElevationExpiree(t *testing.T) {
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	jeton := elever(t, h, c, secret)
	avancer(t, 15*time.Minute-time.Second)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, jeton); w.Code != http.StatusOK {
		t.Fatalf("avant l'échéance : %d", w.Code)
	}
	avancer(t, 2*time.Second) // 15 min 1 s
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, jeton); w.Code != http.StatusForbidden {
		t.Fatalf("après l'échéance : %d", w.Code)
	}
}

func TestElevationAutreSession(t *testing.T) {
	d, h := hub(t)
	id, secret, a := connecteTOTP(t, d, h, "lea@example.test")
	cle := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, cle)
	_, b := connecterMdp(t, h, "lea@example.test")
	w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, b)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("seconde session : %d", w.Code)
	}
	suivre(b, w)

	jeton := elever(t, h, a, secret)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", b, jeton); w.Code != http.StatusForbidden {
		t.Fatalf("jeton d'une autre session : %d", w.Code)
	}

	// Un défi passkey d'élévation ouvert par une session ne sert pas à une autre.
	defi, options := defiPasskey(t, requeteJSON(h, "/auth/elevate/passkey/options", nil, nil, a))
	reponse := json.RawMessage(cle.signer(options))
	if w := requeteJSON(h, "/auth/elevate/passkey", map[string]any{"defi": defi, "reponse": reponse}, nil, b); w.Code != http.StatusForbidden {
		t.Fatalf("défi d'une autre session : %d %s", w.Code, w.Body.String())
	}
	w = requeteJSON(h, "/auth/elevate/passkey", map[string]any{"defi": defi, "reponse": reponse}, nil, a)
	var j struct {
		Jeton string `json:"jeton"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.Jeton == "" {
		t.Fatalf("élévation par passkey : %d %s", w.Code, w.Body.String())
	}
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", a, j.Jeton); w.Code != http.StatusOK {
		t.Fatalf("jeton passkey : %d", w.Code)
	}
}

func TestPasskeyDispense(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	a := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, a)
	defi, options := defiPasskey(t, requeteJSON(h, "/login/passkey/options", nil, nil))
	c := cookieSession(t, requeteJSON(h, "/login/passkey", map[string]any{"defi": defi, "reponse": json.RawMessage(a.signer(options))}, nil))
	if w := websocket(h, "/ws/terminal?device=1&port=console1", c); w.Code != http.StatusOK {
		t.Fatalf("session passkey : %d", w.Code)
	}
	// elevation.js obtient un jeton sans code pour une telle session.
	if w := requeteJSON(h, "/auth/elevate", nil, nil, c); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"jeton"`) {
		t.Fatalf("élévation sans code : %d %s", w.Code, w.Body.String())
	}
}

// websocketEleve ouvre /ws/terminal en présentant le jeton d'élévation
// dans le sous-protocole, comme terminal.js.
func websocketEleve(h http.Handler, chemin string, c *http.Cookie, jeton string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", chemin, nil)
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Protocol", "relais, "+ProtocoleElevation+jeton)
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// lireEtatElevation lit GET /auth/elevate/state.
func lireEtatElevation(t *testing.T, h http.Handler, c *http.Cookie) (int, map[string]bool) {
	t.Helper()
	r := httptest.NewRequest("GET", "/auth/elevate/state", nil)
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Accept", "application/json")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var j map[string]bool
	json.Unmarshal(w.Body.Bytes(), &j)
	return w.Code, j
}

// TestEtatElevationSansLimiteur : elevation.js lit si la session se passe
// de code sans poster /auth/elevate ; ces lectures n'entament pas le
// quota de saisie du code.
func TestEtatElevationSansLimiteur(t *testing.T) {
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	for i := 0; i < essaisDeuxFA+10; i++ {
		if code, j := lireEtatElevation(t, h, c); code != http.StatusOK || j["libre"] {
			t.Fatalf("session TOTP : %d %v", code, j)
		}
	}
	elever(t, h, c, secret) // le quota de saisie est intact

	id := creerUtilisateur(t, d, "max@example.test", mdpTest, "technicien", true)
	a := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, a)
	defi, options := defiPasskey(t, requeteJSON(h, "/login/passkey/options", nil, nil))
	p := cookieSession(t, requeteJSON(h, "/login/passkey", map[string]any{"defi": defi, "reponse": json.RawMessage(a.signer(options))}, nil))
	if code, j := lireEtatElevation(t, h, p); code != http.StatusOK || !j["libre"] {
		t.Fatalf("session passkey : %d %v", code, j)
	}
	// Le jeton sans code d'une session passkey ne passe pas par le limiteur.
	for i := 0; i < essaisDeuxFA+10; i++ {
		if w := requeteJSON(h, "/auth/elevate", nil, nil, p); w.Code != http.StatusOK {
			t.Fatalf("jeton passkey n° %d : %d", i+1, w.Code)
		}
	}
}
