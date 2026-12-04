package bastion

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// pageReseau est un hub de test avec /settings/network et le rebond
// démarré sur un port local libre.
type pageReseau struct {
	d     *app.Deps
	h     http.Handler
	admin *http.Cookie
	tech  *http.Cookie
}

func nouvellePageReseau(t *testing.T, ecoute bool) *pageReseau {
	t.Helper()
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	d := apptest.Deps(t)
	d.Cfg.URLPublique = "https://relais.example.com"
	if ecoute {
		d.Cfg.SSHListen = "127.0.0.1:" + portLibre(t)
		if err := Demarrer(ctx, d); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { acces.Retirer(d.Rebond.(*Serveur)) })
	} else {
		d.Cfg.SSHListen = ""
	}
	mux := http.NewServeMux()
	tunnel.Register(mux, d)
	Register(mux, d)
	p := &pageReseau{d: d, h: auth.Middleware(d, mux)}
	p.admin = p.session(t, "Ana", "admin")
	p.tech = p.session(t, "Tom", "technicien")
	return p
}

// session crée un compte en session complète (second facteur TOTP, donc
// sans élévation d'office) et rend son cookie.
func (p *pageReseau) session(t *testing.T, nom, role string) *http.Cookie {
	t.Helper()
	res, err := p.d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES (?, ?, ?, '!', ?)`,
		strings.ToLower(nom)+"@example.test", nom, role, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	jeton := store.HashJeton("session-" + nom)
	if _, err := p.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "relais_session", Value: jeton}
}

// eleve rend un jeton d'élévation valide pour la session du cookie.
func (p *pageReseau) eleve(t *testing.T, c *http.Cookie) string {
	t.Helper()
	jeton := store.HashJeton("elevation-" + c.Value)
	if _, err := p.d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

func (p *pageReseau) requete(methode, chemin string, form url.Values, c *http.Cookie) *httptest.ResponseRecorder {
	corps := ""
	if form != nil {
		corps = form.Encode()
	}
	r := httptest.NewRequest(methode, chemin, strings.NewReader(corps))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.AddCookie(c)
	w := httptest.NewRecorder()
	p.h.ServeHTTP(w, r)
	return w
}

func portDe(adresse string) string {
	_, p, _ := net.SplitHostPort(adresse)
	return p
}

// TestCarteRebond : la carte montre l'écoute, l'empreinte, l'adresse
// publiée et le port, avec la ligne ports: de docker-compose.
func TestCarteRebond(t *testing.T) {
	p := nouvellePageReseau(t, true)
	pub, err := CleHote(context.Background(), p.d)
	if err != nil {
		t.Fatal(err)
	}
	port := portDe(p.d.Rebond.Ecoute())
	corps := p.requete("GET", "/settings/network", nil, p.admin).Body.String()
	for _, m := range []string{"Rebond SSH", "Tunnel WireGuard", ssh.FingerprintSHA256(pub), p.d.Rebond.Ecoute(),
		`name="port" value="` + port + `"`, `name="adresse"`, `placeholder="relais.example.com"`,
		`ports: - "` + port + `:` + port + `"`, `action="/settings/network/ssh"`, "data-elevation"} {
		if !strings.Contains(corps, strings.ReplaceAll(m, "+", "&#43;")) {
			t.Errorf("carte sans %q", m)
		}
	}
	if strings.Index(corps, "Rebond SSH") < strings.Index(corps, "Tunnel WireGuard") {
		t.Error("carte du rebond avant celle du tunnel")
	}
}

// TestCarteRebondCoupe : RELAIS_SSH_LISTEN=off, la carte le dit et
// n'offre pas de changer le port.
func TestCarteRebondCoupe(t *testing.T) {
	p := nouvellePageReseau(t, false)
	corps := p.requete("GET", "/settings/network", nil, p.admin).Body.String()
	if !strings.Contains(corps, "Rebond SSH") || !strings.Contains(corps, "RELAIS_SSH_LISTEN=off") || strings.Contains(corps, `name="port"`) {
		t.Errorf("carte du rebond coupé :\n%s", corps)
	}
	w := p.requete("POST", "/settings/network/ssh", url.Values{"port": {"2522"}, "elevation": {p.eleve(t, p.admin)}}, p.admin)
	if w.Code != http.StatusConflict {
		t.Fatalf("statut %d", w.Code)
	}
}

// TestChangerRebond : admin élevé seulement ; le nouveau port est ouvert
// à chaud, l'adresse enregistrée, le changement journalisé.
func TestChangerRebond(t *testing.T) {
	p := nouvellePageReseau(t, true)
	avant := p.d.Rebond.Ecoute()
	nouveau := portLibre(t)
	form := url.Values{"port": {nouveau}, "adresse": {"ssh.example.org"}}

	if w := p.requete("POST", "/settings/network/ssh", form, p.tech); w.Code != http.StatusForbidden {
		t.Fatalf("technicien : statut %d", w.Code)
	}
	if w := p.requete("POST", "/settings/network/ssh", form, p.admin); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : statut %d", w.Code)
	}
	if p.d.Rebond.Ecoute() != avant {
		t.Fatal("port changé sans élévation")
	}

	form.Set("elevation", p.eleve(t, p.admin))
	if w := p.requete("POST", "/settings/network/ssh", form, p.admin); w.Code != http.StatusSeeOther {
		t.Fatalf("statut %d : %s", w.Code, w.Body.String())
	}
	if portDe(p.d.Rebond.Ecoute()) != nouveau {
		t.Fatalf("écoute %q, port %s attendu", p.d.Rebond.Ecoute(), nouveau)
	}
	pub, err := LirePublication(context.Background(), p.d)
	if err != nil || pub.Port != nouveau || pub.Hote != "ssh.example.org" {
		t.Fatalf("publication %+v : %v", pub, err)
	}
	var detail string
	if err := p.d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'journal.ssh_settings_changed'`).Scan(&detail); err != nil {
		t.Fatalf("journal : %v", err)
	}
	if !strings.Contains(detail, portDe(avant)+" → "+nouveau) || !strings.Contains(detail, "ssh.example.org") {
		t.Fatalf("journal %q", detail)
	}
}

// TestChangerRebondRefuse : port pris ou saisie invalide, rien ne change
// et l'erreur est affichée.
func TestChangerRebondRefuse(t *testing.T) {
	p := nouvellePageReseau(t, true)
	avant := p.d.Rebond.Ecoute()
	pris, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pris.Close()
	elevation := p.eleve(t, p.admin)
	for _, c := range []struct {
		port, adresse, message string
		code                   int
	}{
		{portDe(pris.Addr().String()), "", "Port indisponible", http.StatusConflict},
		{"99999", "", "Port invalide", http.StatusBadRequest},
		{portDe(avant), "a b\nProxyCommand x", "Adresse invalide", http.StatusBadRequest},
	} {
		w := p.requete("POST", "/settings/network/ssh", url.Values{"port": {c.port}, "adresse": {c.adresse}, "elevation": {elevation}}, p.admin)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.message) {
			t.Errorf("port %q, adresse %q : statut %d, sans %q", c.port, c.adresse, w.Code, c.message)
		}
		if p.d.Rebond.Ecoute() != avant {
			t.Fatalf("écoute changée : %q", p.d.Rebond.Ecoute())
		}
	}
	var n int
	if err := p.d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle IN (?, ?)`, reglagePort, reglageAdresse).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d réglage(s) écrit(s) : %v", n, err)
	}
}
