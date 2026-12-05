package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Adresses de test (RFC 5737) : Wi‑Fi de gestion et eth0.
var (
	ipWifi = netip.MustParseAddr("10.42.0.1")
	ipEth0 = netip.MustParseAddr("192.0.2.10")
)

func adresses(a netip.Addr) func() []netip.Addr {
	return func() []netip.Addr { return []netip.Addr{a} }
}

// fauxTest rend un service avec un technicien, deux profils et un port.
func fauxTest() *local.Faux {
	return &local.Faux{
		EtatBoitier: agentproto.Etat{
			Ports:  []agentproto.Port{{ID: "console1", Nom: "Cisco console", Adaptateur: true, Repond: true}},
			Reseau: agentproto.Reseau{Profil: "atelier", Adresses: []string{"192.0.2.10/24"}},
		},
		EtatHub:          local.EtatHub{Provisionne: true, EnLigne: true, Chemin: "tunnel", Nom: "Relais-04"},
		ListeTechniciens: []agentproto.Technicien{{UtilisateurID: 7, Identifiant: "jdupont", Nom: "Jeanne Dupont"}},
		PINs:             map[string]string{"jdupont": "482193"},
		ListeProfils:     agentproto.Profils{Liste: []agentproto.Profil{{Nom: "atelier"}, {Nom: "Clinique Nord"}}},
		EtatProfil:       agentproto.ProfilEtat{Nom: "atelier", Etat: "actif"},
		ValeursReglages:  agentproto.Reglages{Version: 3, WifiNom: "Relais-04", WifiMotDePasse: "secret-du-wifi", WebReseauClient: "technicien", Fuseau: "Europe/Paris", NTP: "pool.ntp.org"},
	}
}

// client fait des requêtes au gestionnaire en gardant les cookies, comme
// un navigateur arrivé par une interface.
type client struct {
	t       *testing.T
	h       http.Handler
	iface   string
	cookies map[string]*http.Cookie
	langue  string
}

func nouveauClient(t *testing.T, h http.Handler, iface string) *client {
	return &client{t: t, h: h, iface: iface, cookies: map[string]*http.Cookie{}}
}

func (c *client) faire(methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	c.t.Helper()
	var corps io.Reader
	if form != nil {
		corps = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(methode, chemin, corps)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.langue != "" {
		r.Header.Set("Accept-Language", c.langue)
	}
	for _, k := range c.cookies {
		r.AddCookie(k)
	}
	r = r.WithContext(avecInterface(r.Context(), c.iface))
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	for _, k := range w.Result().Cookies() {
		if k.MaxAge < 0 {
			delete(c.cookies, k.Name)
		} else {
			c.cookies[k.Name] = k
		}
	}
	return w
}

func (c *client) get(chemin string) *httptest.ResponseRecorder { return c.faire("GET", chemin, nil) }
func (c *client) post(chemin string, form url.Values) *httptest.ResponseRecorder {
	return c.faire("POST", chemin, form)
}

// requeteSur rend une requête arrivée sur l'adresse locale a.
func requeteSur(methode, cible string, a netip.Addr, port int) *http.Request {
	r := httptest.NewRequest(methode, cible, nil)
	local := &net.TCPAddr{IP: a.AsSlice(), Port: port}
	return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
}

func TestEth0HTTPRedirige(t *testing.T) {
	f := fauxTest()
	a := nouvelleAppli(f, t.TempDir())
	h80 := a.aiguillerHTTP(a.gestionnaire(), adresses(ipWifi), adresses(ipEth0))

	w := httptest.NewRecorder()
	h80.ServeHTTP(w, requeteSur("GET", "http://relais.example.test/connexion?x=1", ipEth0, 80))
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://192.0.2.10/connexion?x=1" {
		t.Fatalf("eth0 en HTTP : %d %q", w.Code, w.Header().Get("Location"))
	}
	// Une connexion par POST n'est jamais servie en clair sur eth0.
	w = httptest.NewRecorder()
	h80.ServeHTTP(w, requeteSur("POST", "/connexion", ipEth0, 80))
	if w.Code != http.StatusPermanentRedirect {
		t.Fatalf("POST eth0 en HTTP : %d", w.Code)
	}
	// Le Wi‑Fi de gestion est servi en HTTP.
	w = httptest.NewRecorder()
	h80.ServeHTTP(w, requeteSur("GET", "/", ipWifi, 80))
	if w.Code != http.StatusOK {
		t.Fatalf("Wi‑Fi : %d", w.Code)
	}
	// Ni le tunnel, ni une autre adresse.
	w = httptest.NewRecorder()
	h80.ServeHTTP(w, requeteSur("GET", "/", netip.MustParseAddr("10.77.0.2"), 80))
	if w.Code != http.StatusForbidden {
		t.Fatalf("autre adresse : %d", w.Code)
	}

	// En HTTPS sur eth0 : mode technicien seulement, la page client
	// renvoie à la connexion.
	h443 := a.aiguillerHTTPS(a.gestionnaire(), adresses(ipEth0))
	w = httptest.NewRecorder()
	h443.ServeHTTP(w, requeteSur("GET", "/", ipEth0, 443))
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/connexion") {
		t.Fatalf("client sur eth0 : %d %q", w.Code, w.Header().Get("Location"))
	}
	w = httptest.NewRecorder()
	h443.ServeHTTP(w, requeteSur("GET", "/connexion", ipEth0, 443))
	if w.Code != http.StatusOK {
		t.Fatalf("connexion sur eth0 : %d", w.Code)
	}
	// Le Wi‑Fi n'est pas servi en HTTPS.
	w = httptest.NewRecorder()
	h443.ServeHTTP(w, requeteSur("GET", "/connexion", ipWifi, 443))
	if w.Code != http.StatusForbidden {
		t.Fatalf("Wi‑Fi en HTTPS : %d", w.Code)
	}
}

func TestEth0Interdit(t *testing.T) {
	for _, valeur := range []string{"non", ""} {
		f := fauxTest()
		f.ValeursReglages.WebReseauClient = valeur
		a := nouvelleAppli(f, t.TempDir())
		h80 := a.aiguillerHTTP(a.gestionnaire(), adresses(ipWifi), adresses(ipEth0))
		h443 := a.aiguillerHTTPS(a.gestionnaire(), adresses(ipEth0))
		for _, c := range []struct {
			h    http.Handler
			port int
		}{{h80, 80}, {h443, 443}} {
			for _, chemin := range []string{"/", "/connexion", "/static/relais.css"} {
				w := httptest.NewRecorder()
				c.h.ServeHTTP(w, requeteSur("GET", chemin, ipEth0, c.port))
				if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "Relais-04") {
					t.Fatalf("%q, :%d %s : %d", valeur, c.port, chemin, w.Code)
				}
			}
		}
		// Le Wi‑Fi reste servi.
		w := httptest.NewRecorder()
		h80.ServeHTTP(w, requeteSur("GET", "/", ipWifi, 80))
		if w.Code != http.StatusOK {
			t.Fatalf("Wi‑Fi : %d", w.Code)
		}
	}
}

func TestEntetes(t *testing.T) {
	c := nouveauClient(t, Nouveau(fauxTest(), t.TempDir()), "wifi")
	w := c.get("/")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP %q", csp)
	}
	if w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%v", w.Header())
	}
	if w := c.get("/connexion"); w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	// Servie en http sur une IP, la page n'a pas Sec-Fetch-Site : il faut
	// que le navigateur y envoie l'Origin de ses propres formulaires, ce que
	// no-referrer empêche (Origin: null).
	if rp := w.Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("Referrer-Policy %q", rp)
	}
}

// TestPOSTOrigine : sur http://10.42.0.1, sans Sec-Fetch-Site, l'Origin
// de la page passe ; null (cadre en bac à sable, page tierce sans
// référent) et un autre port sont refusés.
func TestPOSTOrigine(t *testing.T) {
	cas := []struct {
		origine string
		code    int
	}{
		{"http://10.42.0.1", http.StatusSeeOther},
		{"null", http.StatusForbidden},
		{"http://10.42.0.1:8080", http.StatusForbidden},
		{"http://10.42.0.2", http.StatusForbidden},
	}
	for _, c := range cas {
		f := fauxTest()
		h := Nouveau(f, t.TempDir())
		r := httptest.NewRequest("POST", "http://10.42.0.1/profil/activer", strings.NewReader("nom=Clinique+Nord"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", c.origine)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("Origin %q : %d, attendu %d", c.origine, w.Code, c.code)
		}
	}
}

func TestPOSTAutreOrigine(t *testing.T) {
	f := fauxTest()
	h := Nouveau(f, t.TempDir())
	r := httptest.NewRequest("POST", "/profil/activer", strings.NewReader("nom=Clinique+Nord"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://ailleurs.example.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("%d", w.Code)
	}
	if _, e := f.Profils(); e.Etat != "actif" {
		t.Fatalf("profil activé : %+v", e)
	}
}

func TestServirArret(t *testing.T) {
	avantHTTP, avantHTTPS := adresseHTTP, adresseHTTPS
	adresseHTTP, adresseHTTPS = "127.0.0.1:0", "127.0.0.1:0"
	t.Cleanup(func() { adresseHTTP, adresseHTTPS = avantHTTP, avantHTTPS })
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- Servir(ctx, fauxTest(), t.TempDir(), adresses(ipWifi), adresses(ipEth0)) }()
	annuler()
	if err := <-fini; err != nil {
		t.Fatal(err)
	}
	// Les deux ports pris : Servir rend la main avec les erreurs.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	adresseHTTP, adresseHTTPS = l.Addr().String(), l.Addr().String()
	if err := Servir(context.Background(), fauxTest(), t.TempDir(), adresses(ipWifi), adresses(ipEth0)); err == nil {
		t.Fatal("ports pris sans erreur")
	}
}
