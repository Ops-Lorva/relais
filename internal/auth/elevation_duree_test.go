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

// regler sets the hub's elevation window for the test; reset at the end.
func regler(t *testing.T, duree time.Duration) {
	t.Helper()
	FixerDureeElevation(duree)
	t.Cleanup(func() { FixerDureeElevation(DureeElevationDefaut) })
}

// eleverExpire requests a token with a TOTP code and returns it with its
// validity.
func eleverExpire(t *testing.T, h http.Handler, c *http.Cookie, secret string) (string, time.Duration) {
	t.Helper()
	w := requete(h, "POST", "/auth/elevate", url.Values{"code": {codeSuivant(t, secret)}}, c)
	var j struct {
		Jeton  string `json:"jeton"`
		Expire int64  `json:"expire"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.Jeton == "" {
		t.Fatalf("élévation : %d %s", w.Code, w.Body.String())
	}
	return j.Jeton, time.Unix(j.Expire, 0).Sub(horloge())
}

// connectePasskey opens a session with a passkey.
func connectePasskey(t *testing.T, h http.Handler, a *authentificateur) *http.Cookie {
	t.Helper()
	defi, options := defiPasskey(t, requeteJSON(h, "/login/passkey/options", nil, nil))
	return cookieSession(t, requeteJSON(h, "/login/passkey", map[string]any{"defi": defi, "reponse": json.RawMessage(a.signer(options))}, nil))
}

// codesSecours posts /profile/security/recovery-codes, an account security
// action, with the token jeton ("": none).
func codesSecours(h http.Handler, c *http.Cookie, jeton string) *httptest.ResponseRecorder {
	f := url.Values{}
	if jeton != "" {
		f.Set("elevation", jeton)
	}
	r := httptest.NewRequest("POST", "/profile/security/recovery-codes", strings.NewReader(f.Encode()))
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDureeElevationParDefaut(t *testing.T) {
	d, h := hub(t)
	if DureeElevation() != 15*time.Minute {
		t.Fatalf("défaut : %v", DureeElevation())
	}
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	if _, duree := eleverExpire(t, h, c, secret); duree < 14*time.Minute || duree > 15*time.Minute {
		t.Fatalf("jeton : %v", duree)
	}
}

// TestDureeElevationUneHeure: set to 1 h, a token lasts 1 h and a session
// opened with a passkey passes without a token for its first hour.
func TestDureeElevationUneHeure(t *testing.T) {
	regler(t, time.Hour)
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	id := creerUtilisateur(t, d, "max@example.test", mdpTest, "technicien", true)
	a := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, a)
	p := connectePasskey(t, h, a)
	jeton, duree := eleverExpire(t, h, c, secret)
	if duree < 59*time.Minute || duree > time.Hour {
		t.Fatalf("jeton : %v", duree)
	}
	avancer(t, 40*time.Minute)
	if w := websocket(h, "/ws/terminal?device=1&port=console1", p); w.Code != http.StatusOK {
		t.Fatalf("session passkey à 40 min : %d", w.Code)
	}
	if code, j := lireEtatElevation(t, h, p); code != http.StatusOK || !j["libre"] {
		t.Fatalf("état à 40 min : %d %v", code, j)
	}
	avancer(t, 19*time.Minute)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, jeton); w.Code != http.StatusOK {
		t.Fatalf("jeton à 59 min : %d", w.Code)
	}
	avancer(t, 2*time.Minute)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, jeton); w.Code != http.StatusForbidden {
		t.Fatalf("jeton à 61 min : %d", w.Code)
	}
	if w := websocket(h, "/ws/terminal?device=1&port=console1", p); w.Code != http.StatusForbidden {
		t.Fatalf("session passkey à 61 min : %d", w.Code)
	}
}

// TestDureeElevationBaissee: a token keeps its own end when the setting
// rises, and never outlives a lowered setting.
func TestDureeElevationBaissee(t *testing.T) {
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	court, _ := eleverExpire(t, h, c, secret)
	regler(t, 4*time.Hour)
	avancer(t, 16*time.Minute)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, court); w.Code != http.StatusForbidden {
		t.Fatalf("jeton de 15 min rallongé : %d", w.Code)
	}
	long, _ := eleverExpire(t, h, c, secret)
	FixerDureeElevation(30 * time.Minute)
	avancer(t, 29*time.Minute)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, long); w.Code != http.StatusOK {
		t.Fatalf("jeton à 29 min : %d", w.Code)
	}
	avancer(t, 2*time.Minute)
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, long); w.Code != http.StatusForbidden {
		t.Fatalf("jeton de 4 h au-delà de 30 min : %d", w.Code)
	}
}

// TestElevationCoupee: switched off, any complete session passes the
// actions under elevation, but not the account's security actions.
func TestElevationCoupee(t *testing.T) {
	regler(t, 0)
	d, h := hub(t)
	_, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	// A passkey session keeps its 15 minutes for the account's security.
	id := creerUtilisateur(t, d, "max@example.test", mdpTest, "technicien", true)
	a := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, a)
	p := connectePasskey(t, h, a)
	if w := codesSecours(h, p, ""); w.Code == http.StatusForbidden {
		t.Fatalf("passkey récente : %d", w.Code)
	}
	if w := websocket(h, "/ws/terminal?device=1&port=console1", c); w.Code != http.StatusOK {
		t.Fatalf("sans jeton : %d", w.Code)
	}
	if code, j := lireEtatElevation(t, h, c); code != http.StatusOK || !j["libre"] {
		t.Fatalf("état : %d %v", code, j)
	}
	// elevation.js gets a token without a code; it opens nothing more.
	w := requeteJSON(h, "/auth/elevate", nil, nil, c)
	var libre struct {
		Jeton string `json:"jeton"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &libre) != nil || libre.Jeton == "" {
		t.Fatalf("jeton sans code : %d %s", w.Code, w.Body.String())
	}
	if w := websocketEleve(h, "/ws/terminal?device=1&port=console1", c, libre.Jeton); w.Code != http.StatusOK {
		t.Fatalf("jeton sans code : %d", w.Code)
	}

	// The account's security still asks for the second factor.
	w = codesSecours(h, c, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"stricte":true`) {
		t.Fatalf("sécurité du compte sans jeton : %d %s", w.Code, w.Body.String())
	}
	if w := codesSecours(h, c, libre.Jeton); w.Code != http.StatusForbidden {
		t.Fatalf("sécurité du compte, jeton sans code : %d", w.Code)
	}
	jeton, duree := eleverExpire(t, h, c, secret)
	if duree < 14*time.Minute || duree > 15*time.Minute {
		t.Fatalf("jeton confirmé : %v", duree)
	}
	if w := codesSecours(h, c, jeton); w.Code == http.StatusForbidden {
		t.Fatalf("sécurité du compte, jeton confirmé : %d", w.Code)
	}
	avancer(t, 16*time.Minute)
	if w := codesSecours(h, c, jeton); w.Code != http.StatusForbidden {
		t.Fatalf("sécurité du compte après 15 min : %d", w.Code)
	}
	if w := codesSecours(h, p, ""); w.Code != http.StatusForbidden {
		t.Fatalf("passkey après 15 min : %d", w.Code)
	}
}
