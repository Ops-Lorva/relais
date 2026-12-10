package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// lienFaux replaces the kernel's WireGuard interface.
type lienFaux struct {
	mu      sync.Mutex
	configs []ConfigInterface
	err     error
	etat    agentproto.EtatTunnel
	// apres is called after each configuration (simulated cut).
	apres func()
}

func (l *lienFaux) Configurer(cfg ConfigInterface) error {
	l.mu.Lock()
	l.configs = append(l.configs, cfg)
	err, apres := l.err, l.apres
	l.mu.Unlock()
	if apres != nil {
		apres()
	}
	return err
}

func (l *lienFaux) Etat() (agentproto.EtatTunnel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.etat, nil
}

func (l *lienFaux) derniere(t *testing.T) (ConfigInterface, int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.configs) == 0 {
		t.Fatal("interface jamais configurée")
	}
	return l.configs[len(l.configs)-1], len(l.configs)
}

const urlSecours = "https://relais.example.com/agent/v1"

func messageTunnel(ip, reseau, urlAgent string, version int64) agentproto.Tunnel {
	return agentproto.Tunnel{
		Version: version, IP: ip, Reseau: reseau,
		WireGuard: agentproto.ConfigWG{ClePublique: "Y2xlLWR1LWh1Yg==", PointAcces: "hub.example.test", Port: 51820, IPsAutorisees: []string{"10.77.0.1/32"}},
		URLAgent:  urlAgent, URLSecours: urlSecours,
	}
}

func lireAgentJSON(t *testing.T, dossier string) agentclient.EtatLocal {
	t.Helper()
	e, ok, err := agentclient.LireEtat(filepath.Join(dossier, "agent.json"))
	if err != nil || !ok {
		t.Fatalf("agent.json : ok=%v %v", ok, err)
	}
	return e
}

func TestAppliquerTunnel(t *testing.T) {
	dossier := t.TempDir()
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "cle-privee", URLAgent: urlSecours}
	tun := NouveauTunnel(dossier, lien, e)
	if tun.Etat() != nil {
		t.Fatal("état de tunnel sans configuration")
	}
	if got := tun.URLs(); !reflect.DeepEqual(got, []string{urlSecours}) {
		t.Fatalf("URLs sans tunnel : %v", got)
	}

	m := messageTunnel("10.77.0.2", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 3)
	if err := tun.Appliquer(m); err != nil {
		t.Fatal(err)
	}
	cfg, _ := lien.derniere(t)
	veut := ConfigInterface{
		Nom: "relais0", ClePrivee: "cle-privee", Adresse: netip.MustParsePrefix("10.77.0.2/24"), MTU: 1380,
		Pair: ConfigPair{
			ClePublique: "Y2xlLWR1LWh1Yg==", PointAcces: "hub.example.test:51820",
			IPsAutorisees: []netip.Prefix{netip.MustParsePrefix("10.77.0.0/24")}, Keepalive: 25 * time.Second,
		},
	}
	if !reflect.DeepEqual(cfg, veut) {
		t.Fatalf("config :\n%+v\nattendue :\n%+v", cfg, veut)
	}
	lu := lireAgentJSON(t, dossier)
	if lu.Tunnel == nil || lu.Tunnel.Version != 3 || lu.Tunnel.IP != "10.77.0.2" || lu.URLSecours != urlSecours || lu.Jeton != "j" {
		t.Fatalf("agent.json : %+v", lu)
	}
	if got := tun.URLs(); !reflect.DeepEqual(got, []string{"http://10.77.0.1:8444/agent/v1", urlSecours}) {
		t.Fatalf("URLs : %v", got)
	}
	if et := tun.Etat(); et == nil || et.Cause != "" {
		t.Fatalf("état : %+v", et)
	}
	// Idempotent: the same configuration is set again without error.
	if err := tun.Appliquer(m); err != nil {
		t.Fatal(err)
	}

	// Module missing: the config is kept, the agent goes to the fallback.
	lien.err = ErrNoyau
	if err := tun.Appliquer(m); !errors.Is(err, ErrNoyau) {
		t.Fatalf("erreur : %v", err)
	}
	if got := tun.URLs(); !reflect.DeepEqual(got, []string{urlSecours}) {
		t.Fatalf("URLs sans noyau : %v", got)
	}
	if et := tun.Etat(); et == nil || et.Actif || et.Cause != "noyau" {
		t.Fatalf("état sans noyau : %+v", et)
	}

	// Invalid configuration: refused, nothing is written.
	for _, mauvais := range []agentproto.Tunnel{
		messageTunnel("10.88.0.2", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 4),
		messageTunnel("pas une ip", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 4),
		{Version: 4, IP: "10.77.0.2", Reseau: "10.77.0.0/24", URLAgent: "http://10.77.0.1:8444/agent/v1"},
	} {
		if err := tun.Appliquer(mauvais); err == nil {
			t.Errorf("config invalide acceptée : %+v", mauvais)
		}
	}
	if lu := lireAgentJSON(t, dossier); lu.Tunnel.Version != 3 {
		t.Errorf("config invalide écrite : %+v", lu.Tunnel)
	}
}

func TestCauseUDPBloque(t *testing.T) {
	dossier := t.TempDir()
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{CleWGPrivee: "k"}
	tun := NouveauTunnel(dossier, lien, e)
	horloge := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	tun.maintenant = func() time.Time { return horloge }
	if err := tun.Appliquer(messageTunnel("10.77.0.2", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 1)); err != nil {
		t.Fatal(err)
	}

	horloge = horloge.Add(time.Minute)
	if tun.verifier() || tun.Etat().Cause != "" {
		t.Fatal("UDP bloqué avant 3 min")
	}
	horloge = horloge.Add(3 * time.Minute)
	if !tun.verifier() {
		t.Fatal("changement non signalé")
	}
	if et := tun.Etat(); et.Cause != "udp_bloque" || et.Actif {
		t.Fatalf("état : %+v", et)
	}
	if _, n := lien.derniere(t); n != 2 {
		t.Errorf("%d configurations, 2 attendues (point d'accès résolu de nouveau)", n)
	}
	// The tunnel is still tried first: UDP may come back.
	if got := tun.URLs(); len(got) != 2 {
		t.Errorf("URLs : %v", got)
	}

	lien.etat = agentproto.EtatTunnel{Actif: true, Handshake: horloge.Unix()}
	horloge = horloge.Add(30 * time.Second)
	if !tun.verifier() {
		t.Fatal("retour non signalé")
	}
	if et := tun.Etat(); et.Cause != "" || !et.Actif {
		t.Fatalf("état après retour : %+v", et)
	}
}

func TestRessaiApresEchec(t *testing.T) {
	lien := &lienFaux{err: ErrNoyau}
	tun := NouveauTunnel(t.TempDir(), lien, &agentclient.EtatLocal{CleWGPrivee: "k"})
	horloge := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	tun.maintenant = func() time.Time { return horloge }
	tun.Appliquer(messageTunnel("10.77.0.2", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 1))
	horloge = horloge.Add(time.Minute)
	tun.verifier()
	if _, n := lien.derniere(t); n != 1 {
		t.Fatalf("%d essais avant 5 min", n)
	}
	lien.mu.Lock()
	lien.err = nil
	lien.mu.Unlock()
	horloge = horloge.Add(5 * time.Minute)
	if !tun.verifier() {
		t.Fatal("ressai réussi non signalé")
	}
	if _, n := lien.derniere(t); n != 2 || len(tun.URLs()) != 1+1 {
		t.Fatalf("%d essais, URLs %v", n, tun.URLs())
	}
}

// hubTest is a fake WebSocket hub that accepts any token.
type hubTest struct {
	srv   *httptest.Server
	conns chan *websocket.Conn
}

func nouveauHubTest(t *testing.T) *hubTest {
	h := &hubTest{conns: make(chan *websocket.Conn, 4)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.conns <- c
		<-r.Context().Done()
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hubTest) url() string { return h.srv.URL + "/agent/v1" }

func (h *hubTest) connexion(t *testing.T) *websocket.Conn {
	t.Helper()
	select {
	case c := <-h.conns:
		t.Cleanup(func() { c.CloseNow() })
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("aucune connexion")
		return nil
	}
}

func lireJusqua(t *testing.T, c *websocket.Conn, typ string) agentproto.Message {
	t.Helper()
	ctx, fin := context.WithTimeout(context.Background(), 10*time.Second)
	defer fin()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("lecture : %v", err)
		}
		var m agentproto.Message
		if json.Unmarshal(b, &m) == nil && m.Type == typ {
			return m
		}
	}
}

func ecrire(t *testing.T, c *websocket.Conn, typ string, v any) {
	t.Helper()
	m, _ := agentproto.Nouveau(typ, v)
	b, _ := json.Marshal(m)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func TestRenumerotationAgent(t *testing.T) {
	ancien, nouveau := nouveauHubTest(t), nouveauHubTest(t)
	dossier := t.TempDir()
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "k", HTTPAutorise: true}
	tun := NouveauTunnel(dossier, lien, e)
	if err := tun.Appliquer(messageTunnel("10.77.0.2", "10.77.0.0/24", ancien.url(), 1)); err != nil {
		t.Fatal(err)
	}

	c := &agentclient.Client{
		Jeton:   "j",
		URLs:    tun.URLs,
		Bonjour: func() agentproto.Bonjour { return agentproto.Bonjour{VersionProto: agentproto.VersionProto} },
		Etat:    func() agentproto.Etat { return agentproto.Etat{} },
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel: func(m agentproto.Message) error { return tun.Gerer(m, c.Envoyer) },
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan struct{})
	go func() { c.Executer(ctx); close(fini) }()
	t.Cleanup(func() { annuler(); <-fini })

	ws := ancien.connexion(t)
	lireJusqua(t, ws, agentproto.TBonjour)
	ecrire(t, ws, agentproto.TTunnel, messageTunnel("10.88.0.2", "10.88.0.0/24", nouveau.url(), 2))
	var ok agentproto.TunnelOK
	if err := lireJusqua(t, ws, agentproto.TTunnelOK).Lire(&ok); err != nil || ok.Version != 2 || ok.IP != "10.88.0.2" {
		t.Fatalf("tunnel.ok : %+v %v", ok, err)
	}
	ws2 := nouveau.connexion(t)
	lireJusqua(t, ws2, agentproto.TBonjour)
	cfg, _ := lien.derniere(t)
	if cfg.Adresse != netip.MustParsePrefix("10.88.0.2/24") || cfg.Pair.IPsAutorisees[0] != netip.MustParsePrefix("10.88.0.0/24") {
		t.Fatalf("config : %+v", cfg)
	}
	if lu := lireAgentJSON(t, dossier); lu.Tunnel.IP != "10.88.0.2" || lu.Tunnel.URLAgent != nouveau.url() {
		t.Fatalf("agent.json : %+v", lu.Tunnel)
	}
}

// TestAccuseTunnelApresCoupure: the new address cuts the connection
// before tunnel.ok goes out; the acknowledgement is resent at the next
// connection, after the welcome.
func TestAccuseTunnelApresCoupure(t *testing.T) {
	ancien, nouveau := nouveauHubTest(t), nouveauHubTest(t)
	dossier := t.TempDir()
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "k", HTTPAutorise: true}
	tun := NouveauTunnel(dossier, lien, e)
	if err := tun.Appliquer(messageTunnel("10.77.0.2", "10.77.0.0/24", ancien.url(), 1)); err != nil {
		t.Fatal(err)
	}
	c := &agentclient.Client{
		Jeton:       "j",
		URLs:        tun.URLs,
		Bonjour:     func() agentproto.Bonjour { return agentproto.Bonjour{VersionProto: agentproto.VersionProto} },
		Etat:        func() agentproto.Etat { return agentproto.Etat{} },
		SurConnecte: tun.Reacquitter,
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel: func(m agentproto.Message) error { return tun.Gerer(m, c.Envoyer) },
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan struct{})
	go func() { c.Executer(ctx); close(fini) }()
	t.Cleanup(func() { annuler(); <-fini })

	ws := ancien.connexion(t)
	lireJusqua(t, ws, agentproto.TBonjour)
	lien.mu.Lock()
	lien.apres = func() { ws.CloseNow() }
	lien.mu.Unlock()
	ecrire(t, ws, agentproto.TTunnel, messageTunnel("10.88.0.2", "10.88.0.0/24", nouveau.url(), 2))

	ws2 := nouveau.connexion(t)
	lireJusqua(t, ws2, agentproto.TBonjour)
	ecrire(t, ws2, agentproto.TBienvenue, agentproto.Bienvenue{BoitierID: 4, Nom: "Relais-04"})
	var ok agentproto.TunnelOK
	if err := lireJusqua(t, ws2, agentproto.TTunnelOK).Lire(&ok); err != nil || ok.Version != 2 || ok.IP != "10.88.0.2" {
		t.Fatalf("tunnel.ok : %+v %v", ok, err)
	}
}

// TestRelais0Reel brings up a real WireGuard interface (relaistest0, so
// as not to touch relais0): root and wireguard module required, on the
// box only.
func TestRelais0Reel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_WG_NOYAU") != "1" {
		t.Skip("RELAIS_TEST_WG_NOYAU=1 requis (root, module wireguard)")
	}
	_, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	privee, _, _ := agentclient.NouvelleCleWG()
	lien := NouveauLienNoyau()
	cfg := ConfigInterface{
		Nom: "relaistest0", ClePrivee: privee, Adresse: netip.MustParsePrefix("10.77.0.250/24"), MTU: MTUTunnel,
		Pair: ConfigPair{ClePublique: publique, PointAcces: "192.0.2.1:51820",
			IPsAutorisees: []netip.Prefix{netip.MustParsePrefix("10.77.0.0/24")}, Keepalive: KeepaliveTunnel},
	}
	for range 2 { // idempotent
		if err := lien.Configurer(cfg); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := lien.Etat(); err != nil {
		t.Fatal(err)
	}
}

func TestEtatFournisseurTunnel(t *testing.T) {
	dossier := t.TempDir()
	e := &agentclient.EtatLocal{CleWGPrivee: "k"}
	tun := NouveauTunnel(dossier, &lienFaux{err: ErrNoyau}, e)
	f := NouveauFournisseur(Config{Racine: t.TempDir(), DossierEtat: dossier, Tunnel: tun}, e)
	if et := f.Etat().Tunnel; et != nil {
		t.Fatalf("tunnel sans configuration : %+v", et)
	}
	tun.Appliquer(messageTunnel("10.77.0.2", "10.77.0.0/24", "http://10.77.0.1:8444/agent/v1", 1))
	if et := f.Etat().Tunnel; et == nil || et.Cause != CauseNoyau {
		t.Fatalf("état : %+v", et)
	}
}

// TestURLsHTTP: a fallback URL over http:// is only tried with the
// explicit option (EtatLocal.HTTPAutorise, F3 of the v1 audit); the
// tunnel's URL, over http:// within the tunnel's network, goes encrypted
// through WireGuard and stays allowed, but not outside that network.
func TestURLsHTTP(t *testing.T) {
	const secoursHTTP = "http://relais.example.com:8444/agent/v1"
	for _, c := range []struct {
		nom          string
		secours      string
		tunnel       string
		httpAutorise bool
		veut         []string
	}{
		{"secours http refusé", secoursHTTP, "", false, nil},
		{"secours http autorisé", secoursHTTP, "", true, []string{secoursHTTP}},
		{"secours https", urlSecours, "", false, []string{urlSecours}},
		{"tunnel http, secours http refusé", secoursHTTP, "http://10.77.0.1:8444/agent/v1", false, []string{"http://10.77.0.1:8444/agent/v1"}},
		{"tunnel http hors du réseau du tunnel", urlSecours, "http://192.0.2.1:8444/agent/v1", false, []string{urlSecours}},
		{"tunnel par nom en http", urlSecours, "http://hub.example.test:8444/agent/v1", false, []string{urlSecours}},
	} {
		t.Run(c.nom, func(t *testing.T) {
			e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "cle-privee", URLAgent: c.secours,
				URLSecours: c.secours, HTTPAutorise: c.httpAutorise}
			tun := NouveauTunnel(t.TempDir(), &lienFaux{}, e)
			if c.tunnel != "" {
				m := messageTunnel("10.77.0.2", "10.77.0.0/24", c.tunnel, 3)
				m.URLSecours = c.secours
				if err := tun.Appliquer(m); err != nil {
					t.Fatal(err)
				}
			}
			if got := tun.URLs(); !reflect.DeepEqual(got, c.veut) {
				t.Fatalf("URLs = %v, %v attendu", got, c.veut)
			}
		})
	}
}

// hubCoupable is a fake hub that, when cut, leaves every request hanging
// without an answer (Internet or site UDP lost).
type hubCoupable struct {
	srv     *httptest.Server
	conns   chan *websocket.Conn
	coupe   atomic.Bool
	accepte atomic.Int32
}

func nouveauHubCoupable(t *testing.T) *hubCoupable {
	h := &hubCoupable{conns: make(chan *websocket.Conn, 8)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.coupe.Load() {
			<-r.Context().Done()
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.accepte.Add(1)
		h.conns <- c
		<-r.Context().Done()
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hubCoupable) url() string { return h.srv.URL + "/agent/v1" }

func (h *hubCoupable) connexion(t *testing.T, delai time.Duration) *websocket.Conn {
	t.Helper()
	select {
	case c := <-h.conns:
		t.Cleanup(func() { c.CloseNow() })
		return c
	case <-time.After(delai):
		t.Fatalf("aucune connexion en %v", delai)
		return nil
	}
}

// TestRetourAuTunnelApresCoupure reproduces the Internet outage of the
// production box: tunnel and public URL unreachable, then the new
// resolution of the endpoint fails (site DNS silent); the fallback comes
// back first. When everything comes back, the agent returns to the
// tunnel in less than one return period.
func TestRetourAuTunnelApresCoupure(t *testing.T) {
	tunnel, secours := nouveauHubCoupable(t), nouveauHubCoupable(t)
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "k", HTTPAutorise: true}
	tun := NouveauTunnel(t.TempDir(), lien, e)
	horloge := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	var hmu sync.Mutex
	tun.maintenant = func() time.Time { hmu.Lock(); defer hmu.Unlock(); return horloge }
	avancer := func(d time.Duration) { hmu.Lock(); horloge = horloge.Add(d); hmu.Unlock() }
	m := messageTunnel("127.0.0.2", "127.0.0.0/8", tunnel.url(), 1)
	m.URLSecours = secours.url()
	if err := tun.Appliquer(m); err != nil {
		t.Fatal(err)
	}
	const retour = 300 * time.Millisecond
	c := &agentclient.Client{
		Jeton:   "j",
		URLs:    tun.URLs,
		Retour:  retour,
		Bonjour: func() agentproto.Bonjour { return agentproto.Bonjour{VersionProto: agentproto.VersionProto} },
		Etat:    func() agentproto.Etat { return agentproto.Etat{} },
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan struct{})
	go func() { c.Executer(ctx); close(fini) }()
	t.Cleanup(func() { annuler(); <-fini })
	ws := tunnel.connexion(t, 10*time.Second)
	lireJusqua(t, ws, agentproto.TBonjour)

	// Outage: nothing answers any more, the connection drops.
	tunnel.coupe.Store(true)
	secours.coupe.Store(true)
	ws.CloseNow()
	// No handshake for 3 min: the endpoint does not resolve.
	lien.mu.Lock()
	lien.err = fmt.Errorf("%w relais-wg.example:51820 : lookup relais-wg.example on 8.8.4.4:53: i/o timeout", ErrPointAcces)
	lien.mu.Unlock()
	avancer(4 * time.Minute)
	tun.verifier()

	// The public URL comes back first: the agent connects to it.
	secours.coupe.Store(false)
	ws2 := secours.connexion(t, time.Minute)
	lireJusqua(t, ws2, agentproto.TBonjour)
	// The hub reads the connection (negotiated close on return to the
	// tunnel).
	go func() {
		for {
			if _, _, err := ws2.Read(context.Background()); err != nil {
				return
			}
		}
	}()

	// Everything comes back (the interface, intact, redoes its handshake).
	lien.mu.Lock()
	lien.err = nil
	lien.etat = agentproto.EtatTunnel{Actif: true, Handshake: horloge.Unix()}
	lien.mu.Unlock()
	tunnel.coupe.Store(false)
	ws3 := tunnel.connexion(t, retour+delaiRetourTest)
	lireJusqua(t, ws3, agentproto.TBonjour)
}

// delaiRetourTest: margin for the tunnel attempt and the reconnection.
const delaiRetourTest = 5 * time.Second

// TestUDPBloqueDurablement: the tunnel never comes up; the agent stays on
// the fallback without reconnecting in a loop or filling the journal.
func TestUDPBloqueDurablement(t *testing.T) {
	tunnel, secours := nouveauHubCoupable(t), nouveauHubCoupable(t)
	tunnel.coupe.Store(true)
	lien := &lienFaux{}
	e := &agentclient.EtatLocal{BoitierID: 4, Jeton: "j", CleWGPrivee: "k", HTTPAutorise: true}
	tun := NouveauTunnel(t.TempDir(), lien, e)
	m := messageTunnel("127.0.0.2", "127.0.0.0/8", tunnel.url(), 1)
	m.URLSecours = secours.url()
	if err := tun.Appliquer(m); err != nil {
		t.Fatal(err)
	}
	journal := &journalTest{}
	c := &agentclient.Client{
		Jeton:   "j",
		URLs:    tun.URLs,
		Retour:  100 * time.Millisecond,
		Log:     log.New(journal, "", 0),
		Bonjour: func() agentproto.Bonjour { return agentproto.Bonjour{VersionProto: agentproto.VersionProto} },
		Etat:    func() agentproto.Etat { return agentproto.Etat{} },
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan struct{})
	go func() { c.Executer(ctx); close(fini) }()
	t.Cleanup(func() { annuler(); <-fini })
	ws := secours.connexion(t, 10*time.Second)
	lireJusqua(t, ws, agentproto.TBonjour)

	// Several return periods: each tunnel attempt fails.
	time.Sleep(8 * delaiEssaiTunnel)
	if n := secours.accepte.Load(); n != 1 {
		t.Fatalf("%d connexions au secours, 1 attendue", n)
	}
	if tunnel.accepte.Load() != 0 {
		t.Fatal("connexion par le tunnel bloqué")
	}
	if j := journal.String(); j != "" {
		t.Fatalf("journal : %q", j)
	}
}

// delaiEssaiTunnel: duration of a tunnel attempt without an answer
// (agentclient.delaiPrefere).
const delaiEssaiTunnel = 3 * time.Second

type journalTest struct {
	mu sync.Mutex
	b  []byte
}

func (j *journalTest) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.b = append(j.b, p...)
	return len(p), nil
}

func (j *journalTest) String() string { j.mu.Lock(); defer j.mu.Unlock(); return string(j.b) }
