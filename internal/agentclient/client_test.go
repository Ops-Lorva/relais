package agentclient_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
)

// echeance borne l'attente d'un événement par l'échéance du binaire de test
// (go test -timeout) plutôt que par une durée fixe : sous -race, sur un
// runner chargé, un fsync ou un aller-retour WebSocket peut prendre
// plusieurs secondes. Le dixième restant laisse un échec lisible et le
// temps aux nettoyages.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// --- Faux hub ---

type fauxHub struct {
	t       *testing.T
	jeton   string
	srv     *httptest.Server
	conns   chan *websocket.Conn
	refus   atomic.Int32
	accepte atomic.Int32
	// bloque fait pendre toute requête sans réponse, comme un tunnel
	// dont l'UDP ne passe pas.
	bloque atomic.Bool
}

func nouveauHub(t *testing.T, jeton string) *fauxHub {
	h := &fauxHub{t: t, jeton: jeton, conns: make(chan *websocket.Conn, 8)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.bloque.Load() {
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+h.jeton {
			h.refus.Add(1)
			http.Error(w, "jeton refusé", http.StatusUnauthorized)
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

func (h *fauxHub) url() string { return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/agent/v1" }

func (h *fauxHub) connexion() *websocket.Conn {
	h.t.Helper()
	select {
	case c := <-h.conns:
		h.t.Cleanup(func() { c.CloseNow() })
		return c
	case <-time.After(echeance(h.t)):
		h.t.Fatal("aucune connexion de l'agent")
		return nil
	}
}

func lireMsg(t *testing.T, c *websocket.Conn) agentproto.Message {
	t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("lecture hub : %v", err)
		}
		if typ != websocket.MessageText {
			t.Fatalf("trame binaire inattendue %q", b)
		}
		var m agentproto.Message
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
}

// attendre lit jusqu'au message du type voulu, en ignorant les etat périodiques.
func attendre(t *testing.T, c *websocket.Conn, typ string) agentproto.Message {
	t.Helper()
	for {
		m := lireMsg(t, c)
		if m.Type == typ {
			return m
		}
		if m.Type != agentproto.TEtat {
			t.Fatalf("reçu %s, attendu %s", m.Type, typ)
		}
	}
}

func envoyer(t *testing.T, c *websocket.Conn, typ string, v any) {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// --- Faux flux et fournisseur, pour les tests seulement ---

type fluxTest struct {
	entree  chan []byte // ce que le « port » renvoie
	sortie  chan []byte // ce que l'agent écrit sur le « port »
	ferme   chan struct{}
	unefois sync.Once
}

func nouveauFluxTest() *fluxTest {
	return &fluxTest{entree: make(chan []byte, 8), sortie: make(chan []byte, 8), ferme: make(chan struct{})}
}

func (f *fluxTest) Read(p []byte) (int, error) {
	select {
	case b := <-f.entree:
		return copy(p, b), nil
	case <-f.ferme:
		return 0, io.EOF
	}
}
func (f *fluxTest) Write(p []byte) (int, error) {
	f.sortie <- append([]byte(nil), p...)
	return len(p), nil
}
func (f *fluxTest) Close() error             { f.unefois.Do(func() { close(f.ferme) }); return nil }
func (f *fluxTest) Taille(cols, l int) error { return nil }
func (f *fluxTest) Break() error             { return nil }

type fournisseurTest struct{ flux *fluxTest }

func (p *fournisseurTest) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if o.Port != "console1" {
		return nil, errors.New("port inconnu")
	}
	return p.flux, nil
}

func nouveauClient(h *fauxHub, jeton string) *agentclient.Client {
	return &agentclient.Client{
		URLAgent: h.url(),
		Jeton:    jeton,
		Bonjour: func() agentproto.Bonjour {
			return agentproto.Bonjour{VersionProto: agentproto.VersionProto, VersionAgent: "test", NomHote: "relais-04"}
		},
		Etat: func() agentproto.Etat { return agentproto.Etat{} },
	}
}

func lancer(t *testing.T, c *agentclient.Client) {
	t.Helper()
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	t.Cleanup(func() {
		annuler()
		select {
		case err := <-fini:
			if err != nil {
				t.Errorf("Executer rend %v", err)
			}
		case <-time.After(echeance(t)):
			t.Error("Executer ne rend pas après annulation")
		}
	})
}

// --- Tests ---

func TestAppairer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/pairing" {
			http.NotFound(w, r)
			return
		}
		var d agentproto.DemandeAppairage
		json.NewDecoder(r.Body).Decode(&d)
		if d.Code != "K7Q4-9MZT" {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"erreur":"code refusé"}`)
			return
		}
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{
			BoitierID: 4, Nom: "Relais-04", JetonAgent: "jeton", IPTunnel: "10.77.0.2",
			ReseauTunnel: "10.77.0.0/24", URLAgent: "https://hub.example.test/agent/v1",
		})
	}))
	defer srv.Close()

	rep, err := agentclient.Appairer(context.Background(), srv.URL+"/", true, agentproto.DemandeAppairage{Code: "K7Q4-9MZT", NomHote: "relais-04"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.BoitierID != 4 || rep.JetonAgent != "jeton" || rep.URLAgent != "https://hub.example.test/agent/v1" || rep.WireGuard != nil {
		t.Fatalf("%+v", rep)
	}
	_, err = agentclient.Appairer(context.Background(), srv.URL, true, agentproto.DemandeAppairage{Code: "AAAA-BBBB"})
	if err == nil || !strings.Contains(err.Error(), "code refusé") {
		t.Fatalf("refus : %v", err)
	}
}

func TestEtatLocal(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "agent.json")
	if _, ok, err := agentclient.LireEtat(chemin); ok || err != nil {
		t.Fatalf("état absent : ok=%v err=%v", ok, err)
	}
	e := agentclient.EtatLocal{BoitierID: 4, Nom: "Relais-04", URLAgent: "wss://x/agent/v1", Jeton: "j", CleWGPrivee: "k",
		Ports: map[string]string{"/dev/ttyACM0": "console1"}}
	if err := agentclient.EcrireEtat(chemin, e); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(chemin)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	lu, ok, err := agentclient.LireEtat(chemin)
	if err != nil || !ok || lu.Jeton != "j" || lu.Ports["/dev/ttyACM0"] != "console1" {
		t.Fatalf("%+v ok=%v err=%v", lu, ok, err)
	}
	entrees, _ := os.ReadDir(filepath.Dir(chemin))
	if len(entrees) != 1 {
		t.Fatalf("fichier temporaire resté : %v", entrees)
	}
}

func TestBonjourPuisFlux(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	fl := nouveauFluxTest()
	c.Fournisseur = &fournisseurTest{flux: fl}
	lancer(t, c)

	ws := h.connexion()
	m := lireMsg(t, ws)
	if m.Type != agentproto.TBonjour {
		t.Fatalf("premier message %s", m.Type)
	}
	var b agentproto.Bonjour
	if err := m.Lire(&b); err != nil || b.NomHote != "relais-04" {
		t.Fatalf("%+v %v", b, err)
	}
	envoyer(t, ws, agentproto.TBienvenue, agentproto.Bienvenue{BoitierID: 4, Nom: "Relais-04"})
	envoyer(t, ws, agentproto.TFluxOuvrir, agentproto.OuvrirFlux{Canal: 5, Type: "console", Port: "console1"})
	var ouvert agentproto.FluxCanal
	if err := attendre(t, ws, agentproto.TFluxOuvert).Lire(&ouvert); err != nil || ouvert.Canal != 5 {
		t.Fatalf("%+v %v", ouvert, err)
	}

	// hub → port
	if err := ws.Write(context.Background(), websocket.MessageBinary, agentproto.EncoderTrame(5, []byte("show ver\r"))); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-fl.sortie:
		if string(got) != "show ver\r" {
			t.Fatalf("port a reçu %q", got)
		}
	case <-time.After(echeance(t)):
		t.Fatal("rien sur le port")
	}

	// port → hub
	fl.entree <- []byte("SW#")
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if typ != websocket.MessageBinary {
			continue
		}
		canal, p, err := agentproto.DecoderTrame(data)
		if err != nil || canal != 5 || !bytes.Equal(p, []byte("SW#")) {
			t.Fatalf("trame canal=%d %q %v", canal, p, err)
		}
		break
	}

	envoyer(t, ws, agentproto.TFluxFermer, agentproto.FluxCanal{Canal: 5})
	select {
	case <-fl.ferme:
	case <-time.After(echeance(t)):
		t.Fatal("flux local non fermé")
	}
}

func TestFluxInconnu(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	c.Fournisseur = &fournisseurTest{flux: nouveauFluxTest()}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TFluxOuvrir, agentproto.OuvrirFlux{Canal: 9, Type: "console", Port: "console9"})
	var f agentproto.FluxFerme
	if err := attendre(t, ws, agentproto.TFluxFerme).Lire(&f); err != nil || f.Canal != 9 || f.Raison != "port inconnu" {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestFinDeFluxCoteBoitier(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	fl := nouveauFluxTest()
	c.Fournisseur = &fournisseurTest{flux: fl}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TFluxOuvrir, agentproto.OuvrirFlux{Canal: 2, Type: "console", Port: "console1"})
	attendre(t, ws, agentproto.TFluxOuvert)
	fl.Close()
	var f agentproto.FluxFerme
	if err := attendre(t, ws, agentproto.TFluxFerme).Lire(&f); err != nil || f.Canal != 2 || f.Raison == "" {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestChangementEnvoieEtat(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	changements := make(chan struct{}, 1)
	c.Changements = changements
	c.Etat = func() agentproto.Etat {
		return agentproto.Etat{Ports: []agentproto.Port{{ID: "console1", Adaptateur: true}}}
	}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	changements <- struct{}{}
	var e agentproto.Etat
	if err := attendre(t, ws, agentproto.TEtat).Lire(&e); err != nil || len(e.Ports) != 1 {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestReconnexion(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	debut := time.Now()
	ws.Close(websocket.StatusGoingAway, "redémarrage")
	ws2 := h.connexion()
	attendre(t, ws2, agentproto.TBonjour)
	if d := time.Since(debut); d > 3*time.Second {
		t.Fatalf("reconnexion en %v", d)
	}
}

type tampon struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tampon) Write(p []byte) (int, error) { t.mu.Lock(); defer t.mu.Unlock(); return t.b.Write(p) }
func (t *tampon) String() string              { t.mu.Lock(); defer t.mu.Unlock(); return t.b.String() }

func TestJetonRefuse(t *testing.T) {
	h := nouveauHub(t, "bon")
	c := nouveauClient(h, "mauvais")
	journal := &tampon{}
	c.Log = log.New(journal, "", 0)
	lancer(t, c)
	limite := time.Now().Add(echeance(t))
	for h.refus.Load() < 2 && time.Now().Before(limite) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := h.refus.Load(); n < 2 {
		t.Fatalf("%d tentatives", n)
	}
	if !strings.Contains(journal.String(), "jeton refusé, réappairage nécessaire") {
		t.Fatalf("journal : %q", journal.String())
	}
	if h.accepte.Load() != 0 {
		t.Fatal("connexion acceptée")
	}
}

func TestReglagesStockes(t *testing.T) {
	dir := t.TempDir()
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	c.SurReglages = func(r agentproto.Reglages) error { return agent.StockerReglages(dir, r) }
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TReglages, agentproto.Reglages{Version: 7, WifiNom: "Relais"})
	var ok agentproto.ReglagesOK
	if err := attendre(t, ws, agentproto.TReglagesOK).Lire(&ok); err != nil || ok.Version != 7 {
		t.Fatalf("%+v %v", ok, err)
	}
	st, err := os.Stat(filepath.Join(dir, "reglages.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("reglages.json : %v %v", st, err)
	}
}

func TestNouvelleCleWG(t *testing.T) {
	priv, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	p, err := base64.StdEncoding.DecodeString(priv)
	if err != nil || len(p) != 32 || p[0]&7 != 0 || p[31]&0x80 != 0 || p[31]&0x40 == 0 {
		t.Fatalf("clé privée %q mal formée", priv)
	}
	attendu, _ := curve25519.X25519(p, curve25519.Basepoint)
	if pub != base64.StdEncoding.EncodeToString(attendu) {
		t.Fatal("clé publique ne correspond pas")
	}
}

// --- Intégration avec la vraie passerelle du hub ---

func ouvrirPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("pas de pseudo-terminal : %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	maitre := os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { maitre.Close() })
	return maitre, fmt.Sprintf("/dev/pts/%d", n)
}

func TestAvecPasserelle(t *testing.T) {
	d := apptest.Deps(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO codes_appairage (code_hash, nom, site_id, cree_le, expire_le) VALUES (?, 'Relais-06', 1, ?, ?)`,
		store.HashJeton(agentproto.NormaliserCode("K7Q4-9MZT")), time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	p := passerelle.New(d)
	mux := http.NewServeMux()
	p.Register(mux)
	mux.Handle("/agent/v1", p.HandlerAgents())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	_, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), srv.URL, true, agentproto.DemandeAppairage{
		Code: "k7q4 9mzt", NomHote: "relais-06", CleWGPublique: pub, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}

	maitre, esclave := ouvrirPTY(t)
	racine := t.TempDir()
	if err := os.MkdirAll(filepath.Join(racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	etat := &agentclient.EtatLocal{BoitierID: rep.BoitierID, Nom: rep.Nom, Jeton: rep.JetonAgent}
	f := agent.NouveauFournisseur(agent.Config{Racine: racine, Vitesse: 9600}, etat)
	c := &agentclient.Client{
		URLAgent:    "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/v1",
		Jeton:       rep.JetonAgent,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-06") },
		Etat:        f.Etat,
		Fournisseur: f,
	}
	lancer(t, c)

	limite := time.Now().Add(echeance(t))
	for !p.EnLigne(rep.BoitierID) && time.Now().Before(limite) {
		time.Sleep(20 * time.Millisecond)
	}
	if !p.EnLigne(rep.BoitierID) {
		t.Fatal("boîtier jamais en ligne")
	}
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	fl, err := p.OuvrirFlux(ctx, rep.BoitierID, agentproto.OuvrirFlux{Type: "console", Port: "console1", Cols: 80, Lignes: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()

	if _, err := fl.Write([]byte("show ver\r")); err != nil {
		t.Fatal(err)
	}
	maitre.SetReadDeadline(time.Now().Add(echeance(t)))
	buf := make([]byte, 64)
	n, err := io.ReadAtLeast(maitre, buf, 9)
	if err != nil || string(buf[:n]) != "show ver\r" {
		t.Fatalf("port a reçu %q %v", buf[:n], err)
	}
	maitre.Write([]byte("SW#"))
	n, err = io.ReadAtLeast(fl, buf, 3)
	if err != nil || string(buf[:n]) != "SW#" {
		t.Fatalf("hub a reçu %q %v", buf[:n], err)
	}

	// Câble arraché : le hub voit la fin du flux avec la raison.
	maitre.Close()
	fini := make(chan error, 1)
	go func() {
		for {
			if _, err := fl.Read(buf); err != nil {
				fini <- err
				return
			}
		}
	}()
	select {
	case err := <-fini:
		if err != io.EOF {
			t.Fatalf("Read côté hub : %v", err)
		}
	case <-time.After(echeance(t)):
		t.Fatal("le hub ne voit pas la fin du flux")
	}
	if r, ok := fl.(interface{ Raison() string }); !ok || r.Raison() != "adaptateur retiré" {
		t.Fatal("raison « adaptateur retiré » absente côté hub")
	}
}

func TestBasculeSecours(t *testing.T) {
	tunnel := nouveauHub(t, "jeton")
	tunnel.bloque.Store(true)
	secours := nouveauHub(t, "jeton")
	c := nouveauClient(secours, "jeton")
	c.URLAgent = ""
	c.URLs = func() []string { return []string{tunnel.url(), secours.url()} }
	c.Retour = 200 * time.Millisecond
	debut := time.Now()
	lancer(t, c)
	ws := secours.connexion()
	attendre(t, ws, agentproto.TBonjour)
	if d := time.Since(debut); d > 5*time.Second {
		t.Fatalf("secours atteint en %v", d)
	}

	// Le tunnel répond de nouveau : l'agent y retourne et quitte le secours.
	tunnel.bloque.Store(false)
	ws2 := tunnel.connexion()
	attendre(t, ws2, agentproto.TBonjour)
	ctx, fin := context.WithTimeout(context.Background(), echeance(t))
	defer fin()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			break
		}
	}
	if ctx.Err() != nil {
		t.Fatal("connexion de secours toujours ouverte")
	}
}

// TestRetourVersUneURLApparue : connecté au secours alors que le tunnel
// n'était pas monté (URL absente de la liste), l'agent y retourne dès que
// le tunnel apparaît dans URLs, sans attendre une autre coupure.
func TestRetourVersUneURLApparue(t *testing.T) {
	tunnel := nouveauHub(t, "jeton")
	secours := nouveauHub(t, "jeton")
	c := nouveauClient(secours, "jeton")
	c.URLAgent = ""
	var monte atomic.Bool
	c.URLs = func() []string {
		if monte.Load() {
			return []string{tunnel.url(), secours.url()}
		}
		return []string{secours.url()}
	}
	c.Retour = 200 * time.Millisecond
	lancer(t, c)
	ws := secours.connexion()
	attendre(t, ws, agentproto.TBonjour)

	monte.Store(true)
	ws2 := tunnel.connexion()
	attendre(t, ws2, agentproto.TBonjour)
}

func TestGestionnaires(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	recus := make(chan agentproto.Techniciens, 1)
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTechniciens: func(m agentproto.Message) error {
			var l agentproto.Techniciens
			if err := m.Lire(&l); err != nil {
				return err
			}
			recus <- l
			return c.Envoyer(agentproto.Message{Type: agentproto.TTechniciensOK, Data: json.RawMessage(fmt.Sprintf(`{"version":%d}`, l.Version))})
		},
		agentproto.TTunnel: func(m agentproto.Message) error { return agentclient.ErrReconnecter },
	}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TTechniciens, agentproto.Techniciens{Version: 3})
	select {
	case l := <-recus:
		if l.Version != 3 {
			t.Fatalf("%+v", l)
		}
	case <-time.After(echeance(t)):
		t.Fatal("gestionnaire non appelé")
	}
	var ok agentproto.TechniciensOK
	if err := attendre(t, ws, agentproto.TTechniciensOK).Lire(&ok); err != nil || ok.Version != 3 {
		t.Fatalf("%+v %v", ok, err)
	}
	// Un gestionnaire qui demande la reconnexion la provoque aussitôt.
	debut := time.Now()
	envoyer(t, ws, agentproto.TTunnel, agentproto.Tunnel{Version: 1})
	ws2 := h.connexion()
	attendre(t, ws2, agentproto.TBonjour)
	if d := time.Since(debut); d > 2*time.Second {
		t.Fatalf("reconnexion en %v", d)
	}
}

func TestViderALaConnexion(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	c.SurConnecte = func(envoyer func(agentproto.Message) error) {
		for _, id := range []string{"a", "b"} {
			m, _ := agentproto.Nouveau(agentproto.TTechnicien, agentproto.ModeTechnicien{Identifiant: id, Action: "refus"})
			if err := envoyer(m); err != nil {
				t.Errorf("envoyer : %v", err)
			}
		}
	}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TBienvenue, agentproto.Bienvenue{BoitierID: 4, Nom: "Relais-04"})
	for _, id := range []string{"a", "b"} {
		var mt agentproto.ModeTechnicien
		if err := attendre(t, ws, agentproto.TTechnicien).Lire(&mt); err != nil || mt.Identifiant != id {
			t.Fatalf("%+v %v", mt, err)
		}
	}
	if err := c.Envoyer(agentproto.Message{Type: agentproto.TEtat}); err != nil {
		t.Errorf("Envoyer connecté : %v", err)
	}
}

// TestSurConnecteAvantLesMessagesSuivants : SurConnecte a fini avant que
// le message suivant du hub soit traité ; sinon un profil.activer reçu
// juste après la bienvenue verrait la connexion déjà ouverte comme une
// connexion postérieure à l'activation.
func TestSurConnecteAvantLesMessagesSuivants(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	var fini atomic.Bool
	c.SurConnecte = func(func(agentproto.Message) error) {
		time.Sleep(100 * time.Millisecond)
		fini.Store(true)
	}
	vu := make(chan bool, 1)
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TProfilActiver: func(agentproto.Message) error { vu <- fini.Load(); return nil },
	}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TBienvenue, agentproto.Bienvenue{BoitierID: 4, Nom: "Relais-04"})
	envoyer(t, ws, agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub"})
	select {
	case ok := <-vu:
		if !ok {
			t.Fatal("profil.activer traité avant la fin de SurConnecte")
		}
	case <-time.After(echeance(t)):
		t.Fatal("gestionnaire non appelé")
	}
}

func TestEnvoyerHorsLigne(t *testing.T) {
	c := &agentclient.Client{}
	if err := c.Envoyer(agentproto.Message{Type: agentproto.TEtat}); !errors.Is(err, agentclient.ErrHorsLigne) {
		t.Fatalf("%v", err)
	}
}

func TestEtatDepuisAppairage(t *testing.T) {
	wg := &agentproto.ConfigWG{ClePublique: "cle", PointAcces: "hub.example.test", Port: 51820}
	e := agentclient.EtatDepuisAppairage(agentproto.ReponseAppairage{
		BoitierID: 4, Nom: "Relais-04", JetonAgent: "j", IPTunnel: "10.77.0.2", ReseauTunnel: "10.77.0.0/24",
		URLAgent: "http://10.77.0.1:8444/agent/v1", URLSecours: "https://relais.example.com/agent/v1", WireGuard: wg,
	}, "privee", map[string]string{"/dev/ttyACM0": "console1"})
	if e.Tunnel == nil || e.Tunnel.IP != "10.77.0.2" || e.Tunnel.Reseau != "10.77.0.0/24" || e.Tunnel.WireGuard.ClePublique != "cle" ||
		e.Tunnel.URLAgent != "http://10.77.0.1:8444/agent/v1" || e.URLSecours != "https://relais.example.com/agent/v1" ||
		e.CleWGPrivee != "privee" || e.Ports["/dev/ttyACM0"] != "console1" || e.Jeton != "j" {
		t.Fatalf("%+v", e)
	}
	sans := agentclient.EtatDepuisAppairage(agentproto.ReponseAppairage{URLAgent: "https://relais.example.com/agent/v1"}, "p", nil)
	if sans.Tunnel != nil || sans.URLSecours != "https://relais.example.com/agent/v1" {
		t.Fatalf("sans tunnel : %+v", sans)
	}
}

func TestEnLigne(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	if c.EnLigne() {
		t.Fatal("en ligne avant toute connexion")
	}
	lancer(t, c)
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	if !c.EnLigne() {
		t.Fatal("hors ligne une fois connecté")
	}
	ws.CloseNow()
	limite := time.Now().Add(5 * time.Second)
	for c.EnLigne() {
		if time.Now().After(limite) {
			t.Fatal("toujours en ligne après la coupure")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// etatRevocable pose agent.json et les listes reçues du hub dans un
// dossier neuf et rend le dossier.
func etatRevocable(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := agentclient.EcrireEtat(filepath.Join(dir, "agent.json"), agentclient.EtatLocal{BoitierID: 4, Nom: "Relais-04", Jeton: "j"}); err != nil {
		t.Fatal(err)
	}
	for _, nom := range []string{"techniciens.json", "cles_ssh.json", "reglages.json", "profils.json"} {
		if err := os.WriteFile(filepath.Join(dir, nom), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRevocationNonProvisionne(t *testing.T) {
	dir := etatRevocable(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"erreur":"revoque"}`))
	}))
	t.Cleanup(srv.Close)
	c := &agentclient.Client{
		URLAgent: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/v1", Jeton: "j",
		CheminEtat: filepath.Join(dir, "agent.json"),
		Bonjour:    func() agentproto.Bonjour { return agentproto.Bonjour{} },
		Etat:       func() agentproto.Etat { return agentproto.Etat{} },
		Log:        log.New(io.Discard, "", 0),
	}
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	if err := c.Executer(ctx); !errors.Is(err, agentclient.ErrRevoque) {
		t.Fatalf("Executer : %v", err)
	}
	if _, ok, err := agentclient.LireEtat(filepath.Join(dir, "agent.json")); ok || err != nil {
		t.Fatalf("toujours provisionné (%v)", err)
	}
	// Rien n'est supprimé : agent.json, les listes et les profils réseau
	// du client sont renommés.
	for _, nom := range []string{"agent.json", "techniciens.json", "cles_ssh.json", "reglages.json", "profils.json"} {
		l, _ := filepath.Glob(filepath.Join(dir, nom+".revoque-*"))
		if len(l) != 1 {
			t.Fatalf("%s : %v", nom, l)
		}
		if _, err := os.Stat(filepath.Join(dir, nom)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s toujours là : %v", nom, err)
		}
	}
	l, _ := filepath.Glob(filepath.Join(dir, "agent.json.revoque-*"))
	if e, ok, err := agentclient.LireEtat(l[0]); !ok || err != nil || e.Jeton != "j" {
		t.Fatalf("état renommé illisible : %+v %v", e, err)
	}
}

// TestRevocationSignalee : un dépôt HTTP refusé par « revoque » le
// signale ; la connexion ouverte est coupée et le boîtier repasse en non
// provisionné, comme sur un refus du WebSocket.
func TestRevocationSignalee(t *testing.T) {
	dir := etatRevocable(t)
	h := nouveauHub(t, "j")
	c := nouveauClient(h, "j")
	c.CheminEtat = filepath.Join(dir, "agent.json")
	c.Log = log.New(io.Discard, "", 0)
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	limite := time.Now().Add(echeance(t))
	for !c.EnLigne() {
		if time.Now().After(limite) {
			t.Fatal("jamais connecté")
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.SignalerRevocation()
	c.SignalerRevocation() // deux dépôts refusés à la fois
	if err := <-fini; !errors.Is(err, agentclient.ErrRevoque) {
		t.Fatalf("Executer : %v", err)
	}
	if _, ok, err := agentclient.LireEtat(c.CheminEtat); ok || err != nil {
		t.Fatalf("toujours provisionné (%v)", err)
	}
}

func TestEstRevoque(t *testing.T) {
	for corps, attendu := range map[string]bool{`{"erreur":"revoque"}`: true, `{"erreur":"jeton"}`: false, "jeton refusé": false} {
		res := &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(corps))}
		if agentclient.EstRevoque(res) != attendu {
			t.Errorf("%s : %v", corps, !attendu)
		}
	}
	res := &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"erreur":"revoque"}`))}
	if agentclient.EstRevoque(res) {
		t.Error("403 pris pour une révocation")
	}
}

// Un 401 sans « revoque » (jeton inconnu, règle de source du tunnel) ne
// déprovisionne pas le boîtier : l'agent réessaie.
func TestJetonRefuseSansRevocation(t *testing.T) {
	dir := etatRevocable(t)
	h := nouveauHub(t, "bon")
	c := nouveauClient(h, "mauvais")
	c.CheminEtat = filepath.Join(dir, "agent.json")
	c.Log = log.New(io.Discard, "", 0)
	lancer(t, c)
	limite := time.Now().Add(echeance(t))
	for h.refus.Load() < 2 && time.Now().Before(limite) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok, _ := agentclient.LireEtat(c.CheminEtat); !ok {
		t.Fatal("agent.json renommé sur un simple refus")
	}
}

func TestRevoquerSansEcraser(t *testing.T) {
	dir := etatRevocable(t)
	quand := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	if err := agentclient.Revoquer(filepath.Join(dir, "agent.json"), quand); err != nil {
		t.Fatal(err)
	}
	// Réappairé puis révoqué dans la même seconde : le premier renommage
	// reste intact.
	etat2 := agentclient.EtatLocal{Jeton: "j2"}
	if err := agentclient.EcrireEtat(filepath.Join(dir, "agent.json"), etat2); err != nil {
		t.Fatal(err)
	}
	if err := agentclient.Revoquer(filepath.Join(dir, "agent.json"), quand); err != nil {
		t.Fatal(err)
	}
	l, _ := filepath.Glob(filepath.Join(dir, "agent.json.revoque-*"))
	if len(l) != 2 {
		t.Fatalf("%v", l)
	}
}

// TestAppairerHTTP : un hub en http:// est refusé à l'appairage sans
// l'option explicite, sans qu'aucune requête ne parte (le code ne passe
// pas en clair) ; avec elle, l'appairage se fait.
func TestAppairerHTTP(t *testing.T) {
	var appels atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appels.Add(1)
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, JetonAgent: "j", URLAgent: "https://hub.example.test/agent/v1"})
	}))
	defer srv.Close()
	d := agentproto.DemandeAppairage{Code: "K7Q49MZT", NomHote: "relais-06"}
	for _, u := range []string{srv.URL, strings.ToUpper(srv.URL[:4]) + srv.URL[4:], "ftp://hub.example.test", "hub.example.test"} {
		if _, err := agentclient.Appairer(context.Background(), u, false, d); !errors.Is(err, agentclient.ErrHTTP) {
			t.Fatalf("%s : %v", u, err)
		}
	}
	if appels.Load() != 0 {
		t.Fatalf("%d requêtes envoyées", appels.Load())
	}
	if _, err := agentclient.Appairer(context.Background(), srv.URL, true, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agentclient.ErrHTTP.Error(), "--insecure-http") {
		t.Fatalf("message : %v", agentclient.ErrHTTP)
	}
}

// TestArretAttendGestionnaire : Executer ne rend la main qu'une fois fini
// le gestionnaire en cours ; rien n'écrit plus dans l'état du boîtier
// après l'arrêt de l'agent ou la révocation (Revoquer renomme ces fichiers).
func TestArretAttendGestionnaire(t *testing.T) {
	h := nouveauHub(t, "jeton")
	c := nouveauClient(h, "jeton")
	entre, libere := make(chan struct{}), make(chan struct{})
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TClesSSH: func(agentproto.Message) error {
			close(entre)
			<-libere
			return nil
		},
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	ws := h.connexion()
	attendre(t, ws, agentproto.TBonjour)
	envoyer(t, ws, agentproto.TClesSSH, agentproto.ClesSSH{Version: 1})
	select {
	case <-entre:
	case <-time.After(echeance(t)):
		t.Fatal("gestionnaire non appelé")
	}
	// Le hub lit : la fermeture de la connexion aboutit aussitôt.
	go func() {
		for {
			if _, _, err := ws.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	annuler()
	select {
	case err := <-fini:
		close(libere)
		t.Fatalf("Executer rend %v, gestionnaire encore en cours", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(libere)
	select {
	case err := <-fini:
		if err != nil {
			t.Fatalf("Executer rend %v", err)
		}
	case <-time.After(echeance(t)):
		t.Fatal("Executer ne rend pas après le gestionnaire")
	}
}
