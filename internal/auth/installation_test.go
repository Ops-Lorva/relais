package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// wifiEnregistre est le Wi‑Fi reçu par le faux reglages.EnregistrerWifi.
type wifiEnregistre struct {
	appels   int
	nom, mdp string
	acteurID int64
}

var errFauxWifi = errors.New("Wi‑Fi invalide")

// fauxWifi branche un faux EnregistrerWifi (reglages importe auth, le test
// ne peut pas l'importer) qui refuse un mot de passe de moins de 8
// caractères, comme reglages.
func fauxWifi(t *testing.T) *wifiEnregistre {
	t.Helper()
	e := &wifiEnregistre{}
	avant, avantInvalide := enregistrerWifi, errWifiInvalide
	BrancherWifi(func(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, mdp string) error {
		if len(mdp) < 8 {
			return fmt.Errorf("%w : mot de passe trop court", errFauxWifi)
		}
		e.appels++
		e.nom, e.mdp, e.acteurID = nom, mdp, u.ID
		return nil
	}, errFauxWifi)
	t.Cleanup(func() { enregistrerWifi, errWifiInvalide = avant, avantInvalide })
	return e
}

func etapeInstallation(t *testing.T, d *app.Deps) string {
	t.Helper()
	var e string
	if err := d.DB.QueryRow(`SELECT valeur FROM meta WHERE cle = 'installation_etape'`).Scan(&e); err != nil {
		t.Fatal(err)
	}
	return e
}

func reseauTunnel(t *testing.T, d *app.Deps) netip.Prefix {
	t.Helper()
	tu, _ := tunnel.New(d)
	p, _, err := tu.Reseaux(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// lieu exige le statut attendu et, pour une redirection, sa cible.
func lieu(t *testing.T, quoi string, w *httptest.ResponseRecorder, attendu int, cible string) {
	t.Helper()
	if w.Code != attendu || w.Header().Get("Location") != cible {
		t.Fatalf("%s : %d %q, attendu %d %q", quoi, w.Code, w.Header().Get("Location"), attendu, cible)
	}
}

// installerAdmin crée le premier admin par /setup et inscrit son TOTP ;
// rend son cookie (session ok) et son secret.
func installerAdmin(t *testing.T, d *app.Deps, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	jeton := jetonInstallation(t, d)
	if e := etapeInstallation(t, d); e != "compte" {
		t.Fatalf("étape avant le compte : %q", e)
	}
	w := requete(h, "POST", "/setup", url.Values{"jeton": {jeton}, "email": {"bruno@example.test"},
		"mot_de_passe": {mdpTest}, "confirmation": {mdpTest}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("installation : %d", w.Code)
	}
	c := cookieSession(t, w)
	if e := etapeInstallation(t, d); e != "deuxfa" {
		t.Fatalf("étape après le compte : %q", e)
	}
	w = requete(h, "GET", "/setup/network", nil, c)
	lieu(t, "réseau avant la 2FA", w, http.StatusSeeOther, "/account/security")
	w, secret := inscrireTOTP(t, h, c, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `href="/setup/network"`) {
		t.Fatalf("codes de secours : %d", w.Code)
	}
	return c, secret
}

var reMdpPropose = regexp.MustCompile(`name="wifi_mdp" value="([A-Za-z0-9]{16})"`)

func TestAssistantComplet(t *testing.T) {
	d, h := hub(t)
	wifi := fauxWifi(t)
	c, _ := installerAdmin(t, d, h)

	// Après les codes de secours, le lien du parc mène à l'étape réseau.
	w := requete(h, "GET", "/devices", nil, c)
	lieu(t, "parc pendant l'assistant", w, http.StatusSeeOther, "/setup/network")
	if e := etapeInstallation(t, d); e != "reseau" {
		t.Fatalf("étape après la 2FA : %q", e)
	}
	w = requete(h, "GET", "/setup/network", nil, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="10.77.0.0/24"`) {
		t.Fatalf("page réseau : %d\n%s", w.Code, w.Body.String())
	}
	// Tunnel inactif (RELAIS_WG_ENDPOINT vide) : dit, sans bloquer.
	if !strings.Contains(w.Body.String(), "inactif") {
		t.Fatalf("tunnel inactif non signalé :\n%s", w.Body.String())
	}
	if w := requete(h, "GET", "/setup/wifi", nil, c); w.Header().Get("Location") != "/setup/network" {
		t.Fatalf("Wi‑Fi avant le réseau : %d %q", w.Code, w.Header().Get("Location"))
	}
	w = requete(h, "POST", "/setup/network", url.Values{"network": {"10.77.0.0/24"}}, c)
	lieu(t, "réseau", w, http.StatusSeeOther, "/setup/wifi")
	if p := reseauTunnel(t, d); p.String() != "10.77.0.0/24" {
		t.Fatalf("réseau du tunnel : %s", p)
	}

	w = requete(h, "GET", "/setup/wifi", nil, c)
	m := reMdpPropose.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="wifi_nom" value="Relais"`) || m == nil {
		t.Fatalf("page Wi‑Fi : %d\n%s", w.Code, w.Body.String())
	}
	w = requete(h, "POST", "/setup/wifi", url.Values{"wifi_nom": {"Relais"}, "wifi_mdp": {"court"}}, c)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "mot de passe trop court") || wifi.appels != 0 {
		t.Fatalf("Wi‑Fi refusé : %d %d\n%s", w.Code, wifi.appels, w.Body.String())
	}
	w = requete(h, "POST", "/setup/wifi", url.Values{"wifi_nom": {"Atelier"}, "wifi_mdp": {m[1]}}, c)
	lieu(t, "Wi‑Fi", w, http.StatusSeeOther, "/devices")
	if wifi.appels != 1 || wifi.nom != "Atelier" || wifi.mdp != m[1] || wifi.acteurID == 0 {
		t.Fatalf("Wi‑Fi enregistré : %+v", wifi)
	}
	if e := etapeInstallation(t, d); e != "fini" {
		t.Fatalf("étape finale : %q", e)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("parc après l'assistant : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.setup_finished'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d lignes de fin d'installation au journal", n)
	}
}

func TestAssistantReprend(t *testing.T) {
	d, h := hub(t)
	fauxWifi(t)
	c, secret := installerAdmin(t, d, h)
	requete(h, "GET", "/devices", nil, c)
	requete(h, "POST", "/logout", url.Values{}, c)

	loc, c := connecterMdp(t, h, "bruno@example.test")
	if loc != "/login/verify" {
		t.Fatalf("après le mot de passe : %q", loc)
	}
	w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("second facteur : %d", w.Code)
	}
	suivre(c, w)
	w = requete(h, "GET", w.Header().Get("Location"), nil, c)
	lieu(t, "reprise", w, http.StatusSeeOther, "/setup/network")
	if w := requete(h, "GET", "/settings", nil, c); w.Header().Get("Location") != "/setup/network" {
		t.Fatalf("réglages pendant l'assistant : %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestAssistantChevauchement(t *testing.T) {
	d, h := hub(t)
	fauxWifi(t)
	d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.77.0.0/16")}
	c, _ := installerAdmin(t, d, h)
	avant := reseauTunnel(t, d)

	w := requete(h, "GET", "/setup/network", nil, c)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `value="10.77.0.0/24"`) {
		t.Fatalf("réseau proposé malgré l'hôte : %d\n%s", w.Code, w.Body.String())
	}
	w = requete(h, "POST", "/setup/network", url.Values{"network": {"10.77.0.0/24"}}, c)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "10.77.0.0/16") || !strings.Contains(w.Body.String(), `name="force" value="1"`) {
		t.Fatalf("conflit : %d\n%s", w.Code, w.Body.String())
	}
	if p := reseauTunnel(t, d); p != avant || etapeInstallation(t, d) != "reseau" {
		t.Fatalf("écrit sans confirmation : %s %s", p, etapeInstallation(t, d))
	}
	w = requete(h, "POST", "/setup/network", url.Values{"network": {"10.0.0.0/8"}}, c)
	if w.Code != http.StatusBadRequest || etapeInstallation(t, d) != "reseau" {
		t.Fatalf("réseau invalide : %d", w.Code)
	}
	w = requete(h, "POST", "/setup/network", url.Values{"network": {"10.77.0.0/24"}, "force": {"1"}}, c)
	lieu(t, "continuer quand même", w, http.StatusSeeOther, "/setup/wifi")
	if p := reseauTunnel(t, d); p.String() != "10.77.0.0/24" {
		t.Fatalf("réseau après confirmation : %s", p)
	}
}

func TestAssistantFermeApresFin(t *testing.T) {
	d, h := hub(t)
	wifi := fauxWifi(t)
	c, _ := installerAdmin(t, d, h)
	requete(h, "GET", "/devices", nil, c)
	requete(h, "POST", "/setup/network", url.Values{"network": {"10.78.0.0/24"}, "force": {"1"}}, c)
	requete(h, "POST", "/setup/wifi", url.Values{"wifi_nom": {"Relais"}, "wifi_mdp": {"un mot de passe"}}, c)
	if e := etapeInstallation(t, d); e != "fini" {
		t.Fatalf("étape : %q", e)
	}
	for _, chemin := range []string{"/setup/network", "/setup/wifi"} {
		w := requete(h, "GET", chemin, nil, c)
		lieu(t, "GET "+chemin+" après la fin", w, http.StatusSeeOther, "/devices")
	}
	w := requete(h, "POST", "/setup/network", url.Values{"network": {"10.79.0.0/24"}, "force": {"1"}}, c)
	lieu(t, "POST réseau après la fin", w, http.StatusSeeOther, "/devices")
	requete(h, "POST", "/setup/wifi", url.Values{"wifi_nom": {"Autre"}, "wifi_mdp": {"un mot de passe"}}, c)
	if p := reseauTunnel(t, d); p.String() != "10.78.0.0/24" || wifi.appels != 1 {
		t.Fatalf("assistant rouvert : %s, %d Wi‑Fi", p, wifi.appels)
	}
	if w := requete(h, "GET", "/setup", nil); w.Header().Get("Location") != "/login" {
		t.Fatalf("GET /setup après la fin : %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestHubExistantPasDAssistant(t *testing.T) {
	d, h := hub(t)
	fauxWifi(t)
	// Hub du jalon 1 : un admin existe, aucune étape en base (la migration
	// pose « fini » ; une base de test n'a rien).
	_, _, c := connecteTOTP(t, d, h, "lea@example.test")
	d.DB.Exec(`UPDATE utilisateurs SET role = 'admin' WHERE email = 'lea@example.test'`)
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("parc d'un hub existant : %d %q", w.Code, w.Header().Get("Location"))
	}
	w := requete(h, "GET", "/setup/network", nil, c)
	lieu(t, "assistant d'un hub existant", w, http.StatusSeeOther, "/devices")
	d.DB.Exec(`INSERT INTO meta (cle, valeur) VALUES ('installation_etape', 'fini')`)
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("parc, étape fini : %d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestInstallationSiteParDefaut : un hub neuf n'a aucun site ; le premier
// compte créé, le site par défaut naît, nommé dans la langue de la page
// d'installation, langue que le compte garde.
func TestInstallationSiteParDefaut(t *testing.T) {
	for langue, attendu := range map[string]string{"fr": "Bureau", "en": "Office", "es": "Oficina"} {
		t.Run(langue, func(t *testing.T) {
			d, h := hub(t)
			jeton := jetonInstallation(t, d)
			var n int
			if err := d.DB.QueryRow(`SELECT COUNT(*) FROM sites`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("sites avant l'installation : %d, %v", n, err)
			}
			form := url.Values{"jeton": {jeton}, "email": {"bruno@example.test"}, "mot_de_passe": {mdpTest}, "confirmation": {mdpTest}}
			r := httptest.NewRequest("POST", "/setup", strings.NewReader(form.Encode()))
			r.RemoteAddr = "192.0.2.10:5000"
			r.Header.Set("Accept-Language", langue)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("installation : %d", w.Code)
			}
			var nom string
			if err := d.DB.QueryRow(`SELECT nom FROM sites WHERE par_defaut = 1`).Scan(&nom); err != nil || nom != attendu {
				t.Errorf("site par défaut %q, %v ; attendu %q", nom, err, attendu)
			}
			// Le compte garde la langue de l'installation.
			var l string
			if err := d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE email = 'bruno@example.test'`).Scan(&l); err != nil || l != langue {
				t.Errorf("langue du compte %q, %v ; attendu %q", l, err, langue)
			}
		})
	}
}
