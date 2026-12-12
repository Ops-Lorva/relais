package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
)

func routeur(t *testing.T) http.Handler {
	t.Helper()
	d := apptest.Deps(t)
	hash, err := auth.HacherMotDePasse("un mot de passe long")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('lea@example.test', 'Léa', 'admin', ?, ?)`,
		hash, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	return Nouveau(d, passerelle.New(d))
}

func servir(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// connecter opens a session with the password and treats it as complete
// (second factor outside these tests).
func connecter(t *testing.T, d *app.Deps, h http.Handler) *http.Cookie {
	t.Helper()
	form := url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe long"}}
	r := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range servir(h, r).Result().Cookies() {
		if c.Name == "relais_session" {
			if _, err := d.DB.Exec(`UPDATE sessions_web SET etat = 'ok' WHERE jeton_hash = ?`, store.HashJeton(c.Value)); err != nil {
				t.Fatal(err)
			}
			return c
		}
	}
	t.Fatal("connexion refusée")
	return nil
}

func TestSante(t *testing.T) {
	w := servir(routeur(t), httptest.NewRequest("GET", "/health", nil))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("/health : %d %q", w.Code, w.Body.String())
	}
}

func TestEnTetesSecurite(t *testing.T) {
	w := servir(routeur(t), httptest.NewRequest("GET", "/login", nil))
	if got := w.Header().Get("Content-Security-Policy"); got != "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'" {
		t.Errorf("CSP %q", got)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("nosniff %q", got)
	}
	if got := w.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy %q", got)
	}
	// Plain http, no public URL: no HSTS.
	if got := w.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS over http %q", got)
	}
}

// TestHSTS: Strict-Transport-Security only when the request is in https:
// TLS, an https public URL, or a trusted proxy announcing https; never on
// the word of an untrusted client.
func TestHSTS(t *testing.T) {
	const hsts = "max-age=31536000"
	for _, c := range []struct {
		nom          string
		publique     string
		proxy, proto string
		tls          bool
		attendu      string
	}{
		{nom: "http", attendu: ""},
		{nom: "tls", tls: true, attendu: hsts},
		{nom: "https public URL", publique: "https://relais.example.test", attendu: hsts},
		{nom: "http public URL", publique: "http://relais.example.test", attendu: ""},
		{nom: "trusted proxy https", proxy: "192.0.2.0/24", proto: "https", attendu: hsts},
		{nom: "trusted proxy http", proxy: "192.0.2.0/24", proto: "http", attendu: ""},
		{nom: "untrusted client claims https", proto: "https", attendu: ""},
	} {
		t.Run(c.nom, func(t *testing.T) {
			d := apptest.Deps(t)
			d.Cfg.URLPublique = c.publique
			if c.proxy != "" {
				d.Cfg.ProxiesFiables = []netip.Prefix{netip.MustParsePrefix(c.proxy)}
			}
			r := httptest.NewRequest("GET", "/login", nil)
			if c.proto != "" {
				r.Header.Set("X-Forwarded-Proto", c.proto)
			}
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := servir(Nouveau(d, passerelle.New(d)), r)
			if got := w.Header().Get("Strict-Transport-Security"); got != c.attendu {
				t.Errorf("HSTS %q, want %q", got, c.attendu)
			}
		})
	}
}

func TestCheminsPublics(t *testing.T) {
	h := routeur(t)
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/static/relais.css"},
		{"GET", "/login"},
		{"POST", "/api/v1/pairing"},
		{"GET", "/agent/v1"},
	} {
		w := servir(h, httptest.NewRequest(c.methode, c.chemin, nil))
		if loc := w.Header().Get("Location"); loc == "/login" || loc == "/setup" {
			t.Errorf("%s %s renvoyé vers %s", c.methode, c.chemin, loc)
		}
	}
}

// TestMCPMonte: /mcp is served outside the session, by the MCP server,
// which asks for its key.
func TestMCPMonte(t *testing.T) {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Content-Type", "application/json")
	w := servir(routeur(t), r)
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") || !strings.Contains(w.Body.String(), `"jsonrpc":"2.0"`) {
		t.Fatalf("POST /mcp : %d %v %q", w.Code, w.Header(), w.Body.String())
	}
}

func TestPagesProtegees(t *testing.T) {
	h := routeur(t)
	for _, chemin := range []string{"/", "/devices", "/settings", "/ws/terminal"} {
		w := servir(h, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s anonyme : %d %q", chemin, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestRacine(t *testing.T) {
	d, h := routeurEtDeps(t)
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(connecter(t, d, h))
	w := servir(h, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("/ : %d %q", w.Code, w.Header().Get("Location"))
	}
}
