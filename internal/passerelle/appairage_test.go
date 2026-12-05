package passerelle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

// cleWG est une clé publique WireGuard de forme valide (32 octets en base64).
const cleWG = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// hubAppairage monte la passerelle sur un serveur de test, avec le site 1
// (Clinique Nord) et le code K7Q4-9MZT pour Relais-06, valable 24 h.
func hubAppairage(t *testing.T) (*app.Deps, *httptest.Server) {
	t.Helper()
	d := apptest.Deps(t)
	ctx := context.Background()
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	creerCode(t, d.DB, "K7Q4-9MZT", "Relais-06", time.Now().Add(24*time.Hour))
	mux := http.NewServeMux()
	New(d).Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return d, srv
}

func creerCode(t *testing.T, db *sql.DB, code, nom string, expire time.Time) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO codes_appairage (code_hash, nom, site_id, cree_le, expire_le) VALUES (?, ?, 1, ?, ?)`,
		store.HashJeton(agentproto.NormaliserCode(code)), nom, time.Now().Unix(), expire.Unix())
	if err != nil {
		t.Fatal(err)
	}
}

func appairer(t *testing.T, srv *httptest.Server, code string) (int, []byte) {
	t.Helper()
	corps, _ := json.Marshal(agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-06", CleWGPublique: cleWG, VersionAgent: "0.1.0", Arch: "arm64",
	})
	rep, err := http.Post(srv.URL+"/api/v1/pairing", "application/json", bytes.NewReader(corps))
	if err != nil {
		t.Fatal(err)
	}
	defer rep.Body.Close()
	b, _ := io.ReadAll(rep.Body)
	return rep.StatusCode, b
}

func TestAppairageOK(t *testing.T) {
	d, srv := hubAppairage(t)
	code, corps := appairer(t, srv, "k7q4 9mzt")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	if !strings.Contains(string(corps), `"wireguard":null`) {
		t.Fatalf("wireguard doit valoir null : %s", corps)
	}
	var r agentproto.ReponseAppairage
	if err := json.Unmarshal(corps, &r); err != nil {
		t.Fatal(err)
	}
	if r.Nom != "Relais-06" || r.IPTunnel != "10.77.0.2" || r.ReseauTunnel != "10.77.0.0/24" || r.URLAgent != d.Cfg.URLAgent {
		t.Fatalf("réponse %+v", r)
	}
	if len(r.JetonAgent) < 43 {
		t.Fatalf("jeton trop court : %q", r.JetonAgent)
	}

	var site sql.NullInt64
	var jetonHash, cle, nomHote, version string
	err := d.DB.QueryRow(`SELECT site_id, jeton_hash, cle_wg, nom_hote, version_agent FROM boitiers WHERE id = ?`, r.BoitierID).
		Scan(&site, &jetonHash, &cle, &nomHote, &version)
	if err != nil {
		t.Fatal(err)
	}
	if site.Int64 != 1 || cle != cleWG || nomHote != "relais-06" || version != "0.1.0" {
		t.Fatalf("boîtier site=%v cle=%q hote=%q version=%q", site, cle, nomHote, version)
	}
	if jetonHash != store.HashJeton(r.JetonAgent) {
		t.Fatal("le jeton doit être stocké haché")
	}

	var historique int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = ? AND site_id = 1 AND au IS NULL`, r.BoitierID).Scan(&historique)
	if historique != 1 {
		t.Fatalf("historique boitier_sites : %d ligne(s) ouverte(s)", historique)
	}
	var utilise sql.NullInt64
	var boitier sql.NullInt64
	d.DB.QueryRow(`SELECT utilise_le, boitier_id FROM codes_appairage`).Scan(&utilise, &boitier)
	if !utilise.Valid || boitier.Int64 != r.BoitierID {
		t.Fatalf("code non marqué utilisé : %v %v", utilise, boitier)
	}
	var journal int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.paired' AND boitier_id = ?`, r.BoitierID).Scan(&journal)
	if journal != 1 {
		t.Fatalf("journal : %d ligne(s)", journal)
	}
}

func TestAppairageConcurrent(t *testing.T) {
	d, srv := hubAppairage(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, corps := appairer(t, srv, "K7Q4-9MZT")
			if code == http.StatusForbidden && strings.TrimSpace(string(corps)) != `{"erreur":"code refusé"}` {
				t.Errorf("corps du refus : %s", corps)
			}
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[http.StatusOK] != 1 || codes[http.StatusForbidden] != 9 {
		t.Fatalf("codes : %v", codes)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitiers`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d boîtiers créés", n)
	}
}

func TestAppairageExpire(t *testing.T) {
	d, srv := hubAppairage(t)
	creerCode(t, d.DB, "AAAA-BBBB", "Relais-07", time.Now().Add(-time.Minute))
	code, corps := appairer(t, srv, "AAAA-BBBB")
	if code != http.StatusForbidden || strings.TrimSpace(string(corps)) != `{"erreur":"code refusé"}` {
		t.Fatalf("code %d : %s", code, corps)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitiers`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d boîtiers créés", n)
	}
}

func TestCodeInconnu(t *testing.T) {
	_, srv := hubAppairage(t)
	code, corps := appairer(t, srv, "ZZZZ-ZZZZ")
	if code != http.StatusForbidden || strings.TrimSpace(string(corps)) != `{"erreur":"code refusé"}` {
		t.Fatalf("code %d : %s", code, corps)
	}
}

func TestCodeDejaUtilise(t *testing.T) {
	_, srv := hubAppairage(t)
	if code, corps := appairer(t, srv, "K7Q4-9MZT"); code != http.StatusOK {
		t.Fatalf("premier appairage : %d %s", code, corps)
	}
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusForbidden || strings.TrimSpace(string(corps)) != `{"erreur":"code refusé"}` {
		t.Fatalf("code %d : %s", code, corps)
	}
}

func TestIPSuivante(t *testing.T) {
	d, srv := hubAppairage(t)
	if _, err := d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, cree_le) VALUES ('Relais-01', '10.77.0.2', 1)`); err != nil {
		t.Fatal(err)
	}
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	json.Unmarshal(corps, &r)
	if r.IPTunnel != "10.77.0.3" {
		t.Fatalf("ip_tunnel = %q", r.IPTunnel)
	}
}

func TestReseauTunnelReglage(t *testing.T) {
	d, srv := hubAppairage(t)
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur) VALUES ('tunnel_reseau', '10.88.4.0/28')`); err != nil {
		t.Fatal(err)
	}
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	json.Unmarshal(corps, &r)
	if r.IPTunnel != "10.88.4.2" || r.ReseauTunnel != "10.88.4.0/28" {
		t.Fatalf("réponse %+v", r)
	}
}

func TestReseauTunnelPlein(t *testing.T) {
	d, srv := hubAppairage(t)
	d.DB.Exec(`INSERT INTO reglages (cle, valeur) VALUES ('tunnel_reseau', '10.88.4.0/30')`)
	d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, cree_le) VALUES ('Relais-01', '10.88.4.2', 1)`)
	code, _ := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("code %d", code)
	}
	var utilise sql.NullInt64
	d.DB.QueryRow(`SELECT utilise_le FROM codes_appairage`).Scan(&utilise)
	if utilise.Valid {
		t.Fatal("le code ne doit pas être consommé si l'appairage échoue")
	}
}

func TestLimiteAppairage(t *testing.T) {
	_, srv := hubAppairage(t)
	for i := range 10 {
		if code, _ := appairer(t, srv, "ZZZZ-ZZZZ"); code != http.StatusForbidden {
			t.Fatalf("requête %d : code %d", i+1, code)
		}
	}
	if code, _ := appairer(t, srv, "K7Q4-9MZT"); code != http.StatusTooManyRequests {
		t.Fatalf("11e requête : code %d", code)
	}
}

func TestAppairageCorpsTropGros(t *testing.T) {
	_, srv := hubAppairage(t)
	corps := `{"code":"K7Q4-9MZT","nom_hote":"` + strings.Repeat("a", 64<<10) + `"}`
	rep, err := http.Post(srv.URL+"/api/v1/pairing", "application/json", strings.NewReader(corps))
	if err != nil {
		t.Fatal(err)
	}
	rep.Body.Close()
	if rep.StatusCode != http.StatusBadRequest {
		t.Fatalf("code %d", rep.StatusCode)
	}
}

func TestAppairageCleInvalide(t *testing.T) {
	d, srv := hubAppairage(t)
	corps, _ := json.Marshal(agentproto.DemandeAppairage{Code: "K7Q4-9MZT", NomHote: "relais-06", CleWGPublique: "pas une clé"})
	rep, err := http.Post(srv.URL+"/api/v1/pairing", "application/json", bytes.NewReader(corps))
	if err != nil {
		t.Fatal(err)
	}
	rep.Body.Close()
	if rep.StatusCode != http.StatusBadRequest {
		t.Fatalf("code %d", rep.StatusCode)
	}
	var utilise sql.NullInt64
	d.DB.QueryRow(`SELECT utilise_le FROM codes_appairage`).Scan(&utilise)
	if utilise.Valid {
		t.Fatal("une demande invalide ne consomme pas le code")
	}
}

// appairerDepuis poste un code inconnu sur le gestionnaire depuis distante,
// avec xff en X-Forwarded-For, et rend le statut.
func appairerDepuis(h http.Handler, distante, xff string) int {
	corps, _ := json.Marshal(agentproto.DemandeAppairage{Code: "ZZZZ-ZZZZ", NomHote: "relais-06", VersionAgent: "0.1.0", Arch: "arm64"})
	r := httptest.NewRequest("POST", "/api/v1/pairing", bytes.NewReader(corps))
	r.RemoteAddr = distante
	r.Header.Set("X-Forwarded-For", xff)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func muxDerriere(t *testing.T, fiables ...string) http.Handler {
	t.Helper()
	d := apptest.Deps(t)
	for _, f := range fiables {
		d.Cfg.ProxiesFiables = append(d.Cfg.ProxiesFiables, netip.MustParsePrefix(f))
	}
	mux := http.NewServeMux()
	New(d).Register(mux)
	return mux
}

func TestLimiteAppairageXFFForge(t *testing.T) {
	h := muxDerriere(t, "203.0.113.0/24")
	for i := range 10 {
		if c := appairerDepuis(h, "192.0.2.10:5000", fmt.Sprintf("198.51.100.%d", i+1)); c != http.StatusForbidden {
			t.Fatalf("requête %d : code %d", i+1, c)
		}
	}
	if c := appairerDepuis(h, "192.0.2.10:5000", "198.51.100.99"); c != http.StatusTooManyRequests {
		t.Fatalf("XFF forgé depuis une adresse non fiable accepté : %d", c)
	}
}

func TestLimiteAppairageDerriereProxy(t *testing.T) {
	h := muxDerriere(t, "203.0.113.0/24")
	for i := range 10 {
		if c := appairerDepuis(h, "203.0.113.2:5000", "198.51.100.7"); c != http.StatusForbidden {
			t.Fatalf("requête %d : code %d", i+1, c)
		}
	}
	if c := appairerDepuis(h, "203.0.113.2:5000", "198.51.100.7"); c != http.StatusTooManyRequests {
		t.Fatalf("11e requête du premier client : %d", c)
	}
	if c := appairerDepuis(h, "203.0.113.2:5000", "198.51.100.8"); c != http.StatusForbidden {
		t.Fatalf("second client bloqué par le premier : %d", c)
	}
}

func TestEvenementAppaire(t *testing.T) {
	d, srv := hubAppairage(t)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	if err := json.Unmarshal(corps, &r); err != nil {
		t.Fatal(err)
	}
	if r.URLSecours != d.Cfg.URLAgent {
		t.Errorf("url_secours %q", r.URLSecours)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.BoitierAppaire || e.BoitierID == nil || *e.BoitierID != r.BoitierID || e.Detail["nom"] != "Relais-06" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("boitier.appaire non publié")
	}
}

// TestAppairageAvecTunnel : tunnel actif, l'adresse vient du tunnel, le
// pair est déclaré et la réponse porte la configuration WireGuard.
func TestAppairageAvecTunnel(t *testing.T) {
	d, srv := hubAppairage(t)
	tun := d.Tunnel.(*apptest.FauxTunnel)
	tun.EstActif = true
	tun.Prochaine = netip.MustParseAddr("10.88.0.9")
	tun.Configs[1] = agentproto.Tunnel{
		Version: 3, IP: "10.88.0.9", Reseau: "10.88.0.0/24",
		WireGuard: agentproto.ConfigWG{ClePublique: cleWG, PointAcces: "hub.example.test", Port: 51820, IPsAutorisees: []string{"10.88.0.0/24"}},
		URLAgent:  "http://10.88.0.1:8444/agent/v1", URLSecours: d.Cfg.URLAgent,
	}
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	if err := json.Unmarshal(corps, &r); err != nil {
		t.Fatal(err)
	}
	if r.BoitierID != 1 || r.IPTunnel != "10.88.0.9" || r.ReseauTunnel != "10.88.0.0/24" {
		t.Fatalf("réponse %+v", r)
	}
	if r.WireGuard == nil || r.WireGuard.PointAcces != "hub.example.test" || r.WireGuard.ClePublique != cleWG {
		t.Fatalf("wireguard %+v", r.WireGuard)
	}
	if r.URLAgent != "http://10.88.0.1:8444/agent/v1" || r.URLSecours != d.Cfg.URLAgent {
		t.Fatalf("url_agent %q, url_secours %q", r.URLAgent, r.URLSecours)
	}
	if ip, ok := tun.Pairs[1]; !ok || ip.String() != "10.88.0.9" {
		t.Fatalf("pairs %v", tun.Pairs)
	}
	var enBase string
	d.DB.QueryRow(`SELECT ip_tunnel FROM boitiers WHERE id = 1`).Scan(&enBase)
	if enBase != "10.88.0.9" {
		t.Fatalf("ip_tunnel en base %q", enBase)
	}
	// La configuration remise à l'appairage est celle de la version
	// courante : pas de message tunnel ni de reconnexion à la connexion.
	var version int64
	d.DB.QueryRow(`SELECT tunnel_version FROM boitiers WHERE id = 1`).Scan(&version)
	if version != 3 {
		t.Fatalf("tunnel_version après l'appairage : %d, 3 attendu", version)
	}
}

// TestAppairageSansTunnel : tunnel inactif, réponse du J1.
func TestAppairageSansTunnel(t *testing.T) {
	d, srv := hubAppairage(t)
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	json.Unmarshal(corps, &r)
	if r.WireGuard != nil || r.IPTunnel != "10.77.0.2" || r.URLAgent != d.Cfg.URLAgent || r.URLSecours != d.Cfg.URLAgent {
		t.Fatalf("réponse %+v", r)
	}
	if len(d.Tunnel.(*apptest.FauxTunnel).Pairs) != 0 {
		t.Fatal("pair déclaré sans tunnel")
	}
}

// TestAppairageAuBureau : un code sans site (émis avant le site par
// défaut, ou sans choix) fait arriver le boîtier au site par défaut,
// historique compris.
func TestAppairageAuBureau(t *testing.T) {
	d, srv := hubAppairage(t)
	apptest.SiteParDefaut(t, d.DB, 7, "Bureau")
	if _, err := d.DB.Exec(`UPDATE codes_appairage SET site_id = NULL`); err != nil {
		t.Fatal(err)
	}
	code, corps := appairer(t, srv, "K7Q4-9MZT")
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var r agentproto.ReponseAppairage
	if err := json.Unmarshal(corps, &r); err != nil {
		t.Fatal(err)
	}
	var site sql.NullInt64
	d.DB.QueryRow(`SELECT site_id FROM boitiers WHERE id = ?`, r.BoitierID).Scan(&site)
	var historique int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = ? AND site_id = 7 AND au IS NULL`, r.BoitierID).Scan(&historique)
	if site.Int64 != 7 || historique != 1 {
		t.Errorf("site %v, historique %d", site, historique)
	}
}
