package integration

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// --- Hub avec tunnel ---

// portUDPLibre rend un port UDP local libre. Tiré puis relâché : un autre
// test peut le prendre avant l'écoute. Il ne sert plus qu'au port
// WireGuard du hub, que tunnel.Demarrer ouvre lui-même d'après la
// configuration (le port choisi n'est pas relu).
func portUDPLibre(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// demarrerTunnel monte, comme relais-hub serve, le tunnel WireGuard du hub
// (point d'accès 127.0.0.1, port UDP libre), les listes de techniciens et
// le dossier de sauvegarde, et rend le tunnel. À appeler avant toute
// requête.
func (h *hub) demarrerTunnel(t *testing.T) *tunnel.Tunnel {
	t.Helper()
	port := portUDPLibre(t)
	h.D.Cfg.WGPort = port
	h.D.Cfg.WGEndpoint = fmt.Sprintf("127.0.0.1:%d", port)
	h.D.Cfg.Sauvegardes = t.TempDir()
	tun, err := tunnel.New(h.D)
	if err != nil {
		t.Fatal(err)
	}
	h.D.Tunnel = tun
	ctx, arreter := context.WithCancel(context.Background())
	t.Cleanup(arreter)
	if err := tun.Demarrer(ctx, h.P.HandlerAgents()); err != nil {
		t.Fatal(err)
	}
	techniciens.Demarrer(ctx, h.D)
	return tun
}

// --- Boîtier joint par le tunnel ---

// lienNetstack est l'interface relais0 du boîtier de test : wireguard-go
// sur une pile netstack, en espace utilisateur, sans privilège.
type lienNetstack struct {
	mu     sync.Mutex
	dev    *device.Device
	pile   *netstack.Net
	reseau netip.Prefix
	cfg    agent.ConfigInterface
}

var _ agent.LienWG = (*lienNetstack)(nil)

// Configurer est idempotent comme l'interface du noyau : une configuration
// identique garde le device et les connexions ouvertes ; une autre (nouvelle
// adresse) remplace la pile, ce qui coupe les connexions, comme le noyau
// quand l'adresse change.
func (l *lienNetstack) Configurer(cfg agent.ConfigInterface) error {
	l.mu.Lock()
	identique := l.dev != nil && reflect.DeepEqual(l.cfg, cfg)
	l.mu.Unlock()
	if identique {
		return nil
	}
	privee, err := base64.StdEncoding.DecodeString(cfg.ClePrivee)
	if err != nil {
		return err
	}
	publique, err := base64.StdEncoding.DecodeString(cfg.Pair.ClePublique)
	if err != nil {
		return err
	}
	tdev, pile, err := netstack.CreateNetTUN([]netip.Addr{cfg.Adresse.Addr()}, nil, cfg.MTU)
	if err != nil {
		return err
	}
	dev := device.NewDevice(tdev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	conf := fmt.Sprintf("private_key=%x\npublic_key=%x\nendpoint=%s\npersistent_keepalive_interval=%d\n",
		privee, publique, cfg.Pair.PointAcces, int(cfg.Pair.Keepalive/time.Second))
	for _, p := range cfg.Pair.IPsAutorisees {
		conf += "allowed_ip=" + p.String() + "\n"
	}
	if err := dev.IpcSet(conf); err != nil {
		dev.Close()
		return err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return err
	}
	l.mu.Lock()
	ancien := l.dev
	l.dev, l.pile, l.reseau, l.cfg = dev, pile, cfg.Adresse.Masked(), cfg
	l.mu.Unlock()
	if ancien != nil {
		ancien.Close()
	}
	return nil
}

func (l *lienNetstack) Etat() (agentproto.EtatTunnel, error) {
	l.mu.Lock()
	dev := l.dev
	l.mu.Unlock()
	if dev == nil {
		return agentproto.EtatTunnel{Cause: agent.CauseNoyau}, nil
	}
	conf, err := dev.IpcGet()
	if err != nil {
		return agentproto.EtatTunnel{}, err
	}
	var et agentproto.EtatTunnel
	for _, ligne := range strings.Split(conf, "\n") {
		if v, ok := strings.CutPrefix(ligne, "last_handshake_time_sec="); ok {
			if s, _ := strconv.ParseInt(v, 10, 64); s > et.Handshake {
				et.Handshake = s
			}
		}
	}
	et.Actif = et.Handshake != 0
	return et, nil
}

func (l *lienNetstack) fermer() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dev != nil {
		l.dev.Close()
	}
}

// composer joint les adresses du réseau du tunnel par la pile netstack,
// et les autres par le système.
func (l *lienNetstack) composer(ctx context.Context, reseau, adresse string) (net.Conn, error) {
	l.mu.Lock()
	pile, prefixe := l.pile, l.reseau
	l.mu.Unlock()
	if ap, err := netip.ParseAddrPort(adresse); err == nil && pile != nil && prefixe.Contains(ap.Addr()) {
		return pile.DialContext(ctx, reseau, adresse)
	}
	return (&net.Dialer{}).DialContext(ctx, reseau, adresse)
}

// urlSecoursMorte remplace l'URL publique remise au boîtier : rien n'y
// répond, il ne peut joindre le hub que par le tunnel.
const urlSecoursMorte = "ws://127.0.0.1:1/agent/v1"

// boitierTunnel est le boîtier de test du jalon 2 : console sur
// pseudo-terminal (agentTest), tunnel netstack, techniciens, file
// d'événements et fichiers servis en TFTP et en HTTP sur 127.0.0.1.
type boitierTunnel struct {
	*agentTest
	Etat        agentclient.EtatLocal
	Tunnel      *agent.Tunnel
	Techniciens *agent.Techniciens
	Fichiers    *agent.Fichiers
	Fenetres    *fenetres.Fenetres // dépôts TFTP attendus ; nil : aucun
	File        *agent.Spool
	Client      *agentclient.Client
	TFTP, HTTP  string // adresses où les fichiers préparés sont servis, choisies par lancer
	Arreter     func() // arrête l'agent lancé par lancer
	lien        *lienNetstack
	racine      string
	http        *http.Client
}

// appairerParTunnel appaire un boîtier avec le code, monte son tunnel
// comme « relais-agent appairer » et le sert comme « relais-agent
// service », jusqu'à la fin du test. Son URL de secours ne répond pas :
// il ne joint le hub que par le tunnel.
func appairerParTunnel(t *testing.T, h *hub, code string) *boitierTunnel {
	t.Helper()
	b := appairerBoitierTest(t, h, code, "relais-07")
	if b.Rep.WireGuard == nil || b.Rep.IPTunnel == "" {
		t.Fatalf("appairage sans tunnel : %+v", b.Rep)
	}
	b.Etat.URLSecours = urlSecoursMorte
	b.Etat.Tunnel.URLSecours = urlSecoursMorte
	if err := b.Tunnel.Appliquer(*b.Etat.Tunnel); err != nil {
		t.Fatalf("tunnel : %v", err)
	}
	b.Arreter = b.lancer(t)
	return b
}

// appairerBoitierTest appaire un boîtier avec le code et prépare son état
// (tunnel non monté, agent non lancé : voir lancer).
func appairerBoitierTest(t *testing.T, h *hub, code, nomHote string) *boitierTunnel {
	t.Helper()
	privee, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), h.URL, true, agentproto.DemandeAppairage{
		Code: code, NomHote: nomHote, CleWGPublique: publique, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	b := &boitierTunnel{Etat: agentclient.EtatDepuisAppairage(rep, privee, nil), lien: &lienNetstack{}}
	// Banc en http:// : comme « relais-agent appairer --insecure-http ».
	b.Etat.HTTPAutorise = true
	t.Cleanup(b.lien.fermer)

	maitre, esclave := ouvrirPTY(t)
	b.racine = t.TempDir()
	if err := os.MkdirAll(filepath.Join(b.racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(b.racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	b.agentTest = &agentTest{Rep: rep, Dossier: t.TempDir(), maitre: maitre, reglages: make(chan agentproto.Reglages, 8)}
	go b.equipement()
	dossier := b.Dossier

	b.Tunnel = agent.NouveauTunnel(dossier, b.lien, &b.Etat)
	b.http = &http.Client{Transport: &http.Transport{DialContext: b.lien.composer}}
	if b.Techniciens, err = agent.ChargerTechniciens(dossier); err != nil {
		t.Fatal(err)
	}
	if b.File, err = agent.OuvrirSpool(dossier); err != nil {
		t.Fatal(err)
	}
	// Comme urlFichiers de relais-agent : le tunnel s'il est actif, sinon
	// le secours.
	urlFichiers := func() string {
		urls := b.Tunnel.URLs()
		if et := b.Tunnel.Etat(); et != nil && et.Actif && len(urls) > 0 {
			return urls[0]
		}
		return urls[len(urls)-1]
	}
	if b.Fichiers, err = agent.OuvrirFichiers(dossier, b.http, urlFichiers, b.Etat.Jeton); err != nil {
		t.Fatal(err)
	}
	return b
}

// lancer sert le boîtier comme « relais-agent service » jusqu'à l'appel
// de la fonction rendue, ou à la fin du test : l'arrêter puis le relancer
// joue un boîtier éteint puis rallumé.
func (b *boitierTunnel) lancer(t *testing.T) (arreter func()) {
	t.Helper()
	dossier := b.Dossier
	f := agent.NouveauFournisseur(agent.Config{Racine: b.racine, DossierEtat: dossier, Vitesse: 9600, Tunnel: b.Tunnel, Fichiers: b.Fichiers}, &b.Etat)
	ctx, annuler := context.WithCancel(context.Background())
	var services sync.WaitGroup
	services.Add(3)
	// TFTP : port choisi par le système à la première ouverture, repris
	// tel quel quand le boîtier est relancé. Un port tiré puis relâché
	// avant l'écoute pouvait être pris entre-temps par un autre test.
	adresseTFTP := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	if b.TFTP != "" {
		var err error
		if adresseTFTP, err = net.ResolveUDPAddr("udp4", b.TFTP); err != nil {
			t.Fatal(err)
		}
	}
	tftp, err := net.ListenUDP("udp4", adresseTFTP)
	if err != nil {
		t.Fatalf("TFTP : %v", err)
	}
	b.TFTP = tftp.LocalAddr().String()
	go func() {
		defer services.Done()
		if err := agent.ServirTFTPSur(ctx, tftp, b.Fichiers, filepath.Join(dossier, agent.DossierDepots), b.Fenetres); err != nil {
			t.Errorf("TFTP : %v", err)
		}
	}()
	// HTTP : même règle que TFTP.
	adresseHTTP := b.HTTP
	if adresseHTTP == "" {
		adresseHTTP = "127.0.0.1:0"
	}
	ecouteHTTP, err := net.Listen("tcp4", adresseHTTP)
	if err != nil {
		t.Fatalf("HTTP : %v", err)
	}
	b.HTTP = ecouteHTTP.Addr().String()
	go func() {
		defer services.Done()
		if err := agent.ServirHTTPSur(ctx, ecouteHTTP, b.Fichiers); err != nil {
			t.Errorf("HTTP : %v", err)
		}
	}()
	changements := make(chan struct{}, 1)
	signaler := func() {
		select {
		case changements <- struct{}{}:
		default:
		}
	}
	go func() {
		defer services.Done()
		f.Surveiller(ctx, changements)
	}()
	c := &agentclient.Client{
		URLAgent:    b.Etat.URLAgent,
		Jeton:       b.Etat.Jeton,
		URLs:        b.Tunnel.URLs,
		HTTP:        b.http,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-07") },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: f,
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(dossier, r) },
		SurConnecte: func(envoyer func(agentproto.Message) error) { b.File.Vider(envoyer) },
		// Secours essayé de nouveau vite : les tests ne durent pas 5 min.
		Retour: time.Second,
		Log:    log.New(journalTest{t}, "agent: ", 0),
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel:          func(m agentproto.Message) error { return b.Tunnel.Gerer(m, c.Envoyer) },
		agentproto.TTechniciens:     func(m agentproto.Message) error { return b.Techniciens.Gerer(m, c.Envoyer) },
		agentproto.TFichierPreparer: func(m agentproto.Message) error { return b.Fichiers.Gerer(ctx, m, c.Envoyer, signaler) },
	}
	b.Client = c
	b.Arreter = nil
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	var une sync.Once
	arreter = func() {
		une.Do(func() {
			annuler()
			select {
			case err := <-fini:
				if err != nil {
					t.Errorf("Executer rend %v", err)
				}
			case <-time.After(delaiEtape):
				t.Error("l'agent ne s'arrête pas")
			}
			arretes := make(chan struct{})
			go func() { services.Wait(); close(arretes) }()
			select {
			case <-arretes:
			case <-time.After(delaiEtape):
				t.Error("TFTP, HTTP ou sonde du boîtier ne s'arrêtent pas")
			}
		})
	}
	t.Cleanup(arreter)
	return arreter
}

// lireTFTP lit nom en TFTP (RFC 1350, blocs de 512 octets, sans option)
// comme un équipement réseau.
func lireTFTP(t *testing.T, serveur, nom string) []byte {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dest, err := net.ResolveUDPAddr("udp4", serveur)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteToUDP(append([]byte{0, 1}, nom+"\x00octet\x00"...), dest); err != nil {
		t.Fatal(err)
	}
	var lu bytes.Buffer
	b := make([]byte, 4+512)
	attendu := uint16(1)
	for {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		n, de, err := c.ReadFromUDP(b)
		if err != nil {
			t.Fatalf("TFTP %s : %v", nom, err)
		}
		if n < 4 {
			t.Fatalf("TFTP %s : paquet de %d octets", nom, n)
		}
		switch binary.BigEndian.Uint16(b) {
		case 3: // DATA
		case 5:
			t.Fatalf("TFTP %s : erreur %d %q", nom, binary.BigEndian.Uint16(b[2:]), b[4:n])
		default:
			t.Fatalf("TFTP %s : opcode %d", nom, binary.BigEndian.Uint16(b))
		}
		bloc := binary.BigEndian.Uint16(b[2:])
		if bloc == attendu {
			lu.Write(b[4:n])
			attendu++
		}
		ack := []byte{0, 4, 0, 0}
		binary.BigEndian.PutUint16(ack[2:], bloc)
		if _, err := c.WriteToUDP(ack, de); err != nil {
			t.Fatal(err)
		}
		if n-4 < 512 && bloc == attendu-1 {
			return lu.Bytes()
		}
	}
}

// --- Test ---

// delaiEtape borne chaque attente du parcours : sous charge, une étape
// prend quelques secondes ; au-delà, le test échoue en nommant l'étape au
// lieu de pendre jusqu'à l'échéance du binaire.
const delaiEtape = 45 * time.Second

// attendreAu sonde cond jusqu'à delai de temps où le processus de test a
// tourné. Un sommeil de 20 ms qui dure plus d'une seconde dit que le
// processus était gelé (machine saturée, mémoire épuisée) : l'étape, qui
// tourne dans le même processus, n'a pas pu avancer non plus, ce temps
// n'est pas compté. Un pas qui traîne pendant que le processus tourne
// reste borné à delai.
func attendreAu(t *testing.T, delai time.Duration, quoi string, cond func() bool) {
	t.Helper()
	const pas, seuilGel = 20 * time.Millisecond, time.Second
	limite := time.Now().Add(delai)
	var gele time.Duration
	for !cond() {
		if time.Now().After(limite) {
			t.Fatalf("délai de %v dépassé : %s (processus gelé %v en plus, non compté)", delai, quoi, gele.Round(time.Millisecond))
		}
		avant := time.Now()
		time.Sleep(pas)
		if gel := time.Since(avant) - pas; gel > seuilGel {
			gele += gel
			limite = limite.Add(gel)
		}
	}
}

// TestBoutEnBoutJalon2 parcourt le jalon 2 : assistant et double
// authentification de l'admin, invitation d'une technicienne et son PIN,
// appairage d'un boîtier qui ne joint le hub que par le tunnel WireGuard,
// entrée en mode technicien sur le boîtier, terminal après revalidation,
// fichier de la bibliothèque préparé sur le boîtier puis lu en TFTP et en
// HTTP, sauvegarde téléchargée et restaurée dans un second hub, et
// révocation qui coupe le boîtier et retire son pair.
func TestBoutEnBoutJalon2(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	tun := h.demarrerTunnel(t)
	ctx := context.Background()

	// Assistant complet : compte, TOTP, réseau du tunnel, Wi‑Fi.
	admin := installer(t, h)
	if r := exiger(t, "réseau du tunnel", admin.get("/settings/network"), http.StatusOK); !strings.Contains(r.Corps, "10.77.0.0/24") {
		t.Fatalf("réseau du tunnel absent :\n%s", extrait(r.Corps))
	}
	clinique := creerSite(t, admin, "Clinique Nord")

	// Invitation, inscription TOTP, puis PIN choisi (revalidation exigée).
	lea := creerTechnicien(t, h, admin, "Léa", clinique)
	const pinLea = "58392040"
	choix := url.Values{"pin": {pinLea}, "confirmation": {pinLea}}
	exiger(t, "PIN sans revalidation", lea.post("/profile/pin/choose", choix), http.StatusForbidden)
	choix.Set("elevation", lea.elever())
	exiger(t, "PIN choisi", lea.post("/profile/pin/choose", choix), http.StatusOK)
	var leaID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE nom = 'Léa'`).Scan(&leaID); err != nil {
		t.Fatal(err)
	}
	identifiant, err := techniciens.Identifiant(ctx, h.D, leaID)
	if err != nil || identifiant == "" {
		t.Fatalf("identifiant de Léa : %q %v", identifiant, err)
	}
	if n := compter(t, h, `SELECT COUNT(*) FROM journal WHERE detail LIKE ?`, "%"+pinLea+"%"); n != 0 {
		t.Fatal("PIN en clair au journal")
	}

	// Appairage : le boîtier reçoit sa config WireGuard et ne joint le hub
	// que par le tunnel (l'URL de secours ne répond pas).
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{
		"nom": {"Relais-07"}, "site_id": {strconv.FormatInt(clinique, 10)},
	}), http.StatusOK)
	b := appairerParTunnel(t, h, codeAffiche(t, r.Corps))
	id := b.Rep.BoitierID
	// À sa première connexion, le boîtier reçoit la version courante de sa
	// configuration (message tunnel), l'acquitte et se reconnecte.
	attendreAu(t, delaiEtape, "configuration du tunnel acquittée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND tunnel_version > 0`, id) == 1
	})
	attendreAu(t, delaiEtape, "Relais-07 en ligne", func() bool { return h.P.EnLigne(id) })
	attendreAu(t, delaiEtape, "console1 de Relais-07 signalée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id) == 1
	})
	if a := h.P.Adresse(id); a.String() != b.Rep.IPTunnel {
		t.Fatalf("connexion vue de %s, %s (tunnel) attendue", a, b.Rep.IPTunnel)
	}
	if !strings.HasPrefix(b.Rep.IPTunnel, "10.77.0.") {
		t.Fatalf("IP de tunnel %q hors du réseau choisi", b.Rep.IPTunnel)
	}
	if _, ok := tun.EtatPairs()[id]; !ok {
		t.Fatal("pair du boîtier absent du tunnel")
	}

	// Liste des techniciens reçue à la connexion ; entrée en mode
	// technicien sur le boîtier, refus d'un mauvais PIN, nom au journal.
	attendreAu(t, delaiEtape, "Léa dans la liste du boîtier", func() bool {
		for _, tech := range b.Techniciens.Liste() {
			if tech.Identifiant == identifiant {
				return true
			}
		}
		return false
	})
	quand := time.Now()
	if mt, err := agent.EntrerTechnicien(b.Dossier, identifiant, "111222", "ssh", "", quand); err != nil || mt.Action != "refus" {
		t.Fatalf("mauvais PIN : %+v %v", mt, err)
	}
	mt, err := agent.EntrerTechnicien(b.Dossier, identifiant, pinLea, "ssh", "", quand.Add(time.Second))
	if err != nil || mt.Action != "entree" || mt.Nom != "Léa" {
		t.Fatalf("bon PIN : %+v %v", mt, err)
	}
	// La file part comme dans relais-agent : à la connexion, puis
	// périodiquement ; hors ligne, elle attend.
	attendreAu(t, delaiEtape, "entrée de Léa au journal du hub", func() bool {
		b.File.Vider(b.Client.Envoyer)
		return compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'journal.technician_mode_on' AND acteur = 'Léa' AND boitier_id = ?`, id) == 1
	})

	// Terminal par le tunnel, après revalidation.
	tm, _, err := admin.ouvrirTerminal(id, "console1")
	if err != nil {
		t.Fatalf("console : %v", err)
	}
	tm.taper("show version\r")
	attendreAu(t, delaiEtape, "l'équipement reçoit show version", func() bool { return strings.Contains(b.Recu(), "show version\r") })
	attendreAu(t, delaiEtape, "SW# dans le navigateur", func() bool { return strings.Contains(tm.Sortie(), "SW#") })
	tm.fermer()
	attendreAu(t, delaiEtape, "session de terminal close", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM sessions_terminal WHERE boitier_id = ? AND fin IS NOT NULL`, id) == 1
	})

	// Bibliothèque → boîtier : téléchargé par le tunnel, servi en TFTP et
	// en HTTP à l'identique.
	r = exiger(t, "dossier", admin.post("/library/folders", url.Values{"parent": {""}, "nom": {"Images Cisco"}}), http.StatusSeeOther)
	dossier := idDans(t, r.Location, "folder=")
	contenu := bytes.Repeat([]byte("image IOS de test\n"), 300)
	const nom = "c2960-test.bin"
	r = exiger(t, "envoi", admin.envoyer("/library/files",
		[][2]string{{"dossier", strconv.FormatInt(dossier, 10)}, {"type", "Image système"}}, "fichier", nom, contenu), http.StatusSeeOther)
	fichier := idDans(t, exiger(t, "dossier après envoi", admin.get(r.Location), http.StatusOK).Corps, `data-sel="`)
	exiger(t, "préparation sur le boîtier", admin.post(fmt.Sprintf("/library/files/%d/send", fichier), url.Values{
		"boitier": {strconv.FormatInt(id, 10)}, "duree": {"2"},
	}), http.StatusSeeOther)
	attendreAu(t, delaiEtape, "fichier servi par le boîtier", func() bool { _, ok := b.Fichiers.Servi(nom, time.Now()); return ok })
	attendu := sha512.Sum512(contenu)
	if lu := lireTFTP(t, b.TFTP, nom); sha512.Sum512(lu) != attendu {
		t.Fatalf("TFTP : %d octets, empreinte différente", len(lu))
	}
	res, err := (&http.Client{Timeout: delaiEtape}).Get("http://" + b.HTTP + "/" + nom)
	if err != nil {
		t.Fatal(err)
	}
	lu, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || sha512.Sum512(lu) != attendu {
		t.Fatalf("HTTP : %d, %d octets, %v", res.StatusCode, len(lu), err)
	}
	attendreAu(t, delaiEtape, "fichier prêt dans la page du hub", func() bool {
		return strings.Contains(admin.get(fmt.Sprintf("/library/files/%d", fichier)).Corps, `<i class="dot ok"></i> Relais-07`)
	})

	// Sauvegarde (relais-hub backup), téléchargée après revalidation,
	// restaurée dans un second dossier, sur lequel un hub redémarre.
	a, err := sauvegardes.Creer(ctx, h.D, sauvegardes.LigneDeCommande)
	if err != nil {
		t.Fatal(err)
	}
	exiger(t, "archive sans revalidation", admin.get("/settings/storage/archives/"+a.Nom), http.StatusForbidden)
	r = exiger(t, "archive", admin.post("/settings/storage/archives/"+a.Nom, url.Values{"elevation": {admin.elever()}}), http.StatusOK)
	telechargee := filepath.Join(t.TempDir(), a.Nom)
	if err := os.WriteFile(telechargee, []byte(r.Corps), 0o600); err != nil {
		t.Fatal(err)
	}
	restaure := t.TempDir()
	if _, err := sauvegardes.Restaurer(ctx, app.Config{Donnees: restaure, Cle: cleA, SourceCle: "env"}, telechargee, "", false, time.Now()); err != nil {
		t.Fatalf("restauration : %v", err)
	}
	h2, err := demarrerHub(t, restaure, cleA, "")
	if err != nil {
		t.Fatalf("hub restauré : %v", err)
	}
	if n := compter(t, h2, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND nom = 'Relais-07'`, id); n != 1 {
		t.Error("boîtier absent du hub restauré")
	}
	if n := compter(t, h2, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND pin_le IS NOT NULL`, leaID); n != 1 {
		t.Error("technicienne ou son PIN absents du hub restauré")
	}
	var chemin string
	if err := h2.D.DB.QueryRow(`SELECT chemin FROM fichiers WHERE id = ?`, fichier).Scan(&chemin); err != nil {
		t.Fatalf("fichier absent du hub restauré : %v", err)
	}
	if _, err := os.Stat(filepath.Join(restaure, filepath.FromSlash(chemin))); err != nil {
		t.Errorf("contenu du fichier absent du hub restauré : %v", err)
	}

	// Révocation : connexion fermée, pair retiré, plus de retour.
	exiger(t, "révocation", admin.post(fmt.Sprintf("/devices/%d/revoke", id), url.Values{"confirm": {"1"}}), http.StatusSeeOther)
	attendreAu(t, delaiEtape, "Relais-07 hors ligne", func() bool { return !h.P.EnLigne(id) })
	if _, ok := tun.EtatPairs()[id]; ok {
		t.Error("pair du boîtier révoqué encore dans le tunnel")
	}
	time.Sleep(2 * time.Second)
	if h.P.EnLigne(id) {
		t.Error("boîtier révoqué de nouveau en ligne")
	}
}

// compter rend le résultat d'une requête COUNT(*) sur la base du hub.
func compter(t *testing.T, h *hub, requete string, args ...any) int {
	t.Helper()
	var n int
	if err := h.D.DB.QueryRow(requete, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// codeAppairage crée par la page d'ajout un code pour le boîtier nom.
func codeAppairage(t *testing.T, admin *navigateur, nom string, siteID int64) string {
	t.Helper()
	r := exiger(t, "code d'appairage de "+nom, admin.post("/devices/new", url.Values{
		"nom": {nom}, "site_id": {strconv.FormatInt(siteID, 10)},
	}), http.StatusOK)
	return codeAffiche(t, r.Corps)
}

// adresseTunnel lit l'adresse de tunnel en base du boîtier et sa cible de
// renumérotation ("" si aucune).
func adresseTunnel(t *testing.T, h *hub, id int64) (ip, cible string) {
	t.Helper()
	if err := h.D.DB.QueryRow(`SELECT IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, '') FROM boitiers WHERE id = ?`, id).Scan(&ip, &cible); err != nil {
		t.Fatal(err)
	}
	return ip, cible
}

// connecteDepuis attend le boîtier en ligne, connecté depuis une adresse
// du réseau p.
func connecteDepuis(t *testing.T, h *hub, id int64, p netip.Prefix) {
	t.Helper()
	attendreAu(t, delaiEtape, fmt.Sprintf("boîtier %d connecté depuis %s", id, p), func() bool {
		return h.P.EnLigne(id) && p.Contains(h.P.Adresse(id))
	})
}

// TestRenumerotationBoitierHorsLigne : le réseau du tunnel change alors
// qu'un boîtier est éteint ; le boîtier en ligne bascule tout de suite,
// l'autre à son retour, et la renumérotation se termine avec les deux.
func TestRenumerotationBoitierHorsLigne(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	tun := h.demarrerTunnel(t)
	ctx := context.Background()
	admin := installer(t, h)
	clinique := creerSite(t, admin, "Clinique Nord")
	ancien, nouveau := netip.MustParsePrefix("10.77.0.0/24"), netip.MustParsePrefix("10.78.0.0/24")

	a := appairerParTunnel(t, h, codeAppairage(t, admin, "Relais-07", clinique))
	b := appairerParTunnel(t, h, codeAppairage(t, admin, "Relais-08", clinique))
	connecteDepuis(t, h, a.Rep.BoitierID, ancien)
	connecteDepuis(t, h, b.Rep.BoitierID, ancien)

	b.Arreter()
	attendreAu(t, delaiEtape, "Relais-08 hors ligne", func() bool { return !h.P.EnLigne(b.Rep.BoitierID) })

	var bruno app.Utilisateur
	if err := h.D.DB.QueryRow(`SELECT id, nom FROM utilisateurs WHERE email = 'bruno@exemple.test'`).Scan(&bruno.ID, &bruno.Nom); err != nil {
		t.Fatal(err)
	}
	if err := tun.ChangerReseau(ctx, &bruno, nouveau); err != nil {
		t.Fatalf("changement de réseau : %v", err)
	}

	// Le boîtier en ligne bascule seul ; l'autre reste attendu.
	connecteDepuis(t, h, a.Rep.BoitierID, nouveau)
	attendreAu(t, delaiEtape, "bascule de Relais-07 validée", func() bool {
		ip, cible := adresseTunnel(t, h, a.Rep.BoitierID)
		return cible == "" && nouveau.Contains(netip.MustParseAddr(ip))
	})
	e, err := tun.Renumerotation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !e.EnCours || len(e.Attente) != 1 || e.Attente[0] != "Relais-08" {
		t.Fatalf("renumérotation pendant que Relais-08 est éteint : %+v", e)
	}
	if ip, cible := adresseTunnel(t, h, b.Rep.BoitierID); !ancien.Contains(netip.MustParseAddr(ip)) || cible == "" {
		t.Fatalf("Relais-08 éteint : ip %q, cible %q", ip, cible)
	}

	// Rallumé, il joint le hub par l'ancien réseau, reçoit sa nouvelle
	// adresse et revient par le nouveau.
	b.lancer(t)
	connecteDepuis(t, h, b.Rep.BoitierID, nouveau)
	attendreAu(t, delaiEtape, "fin de la renumérotation", func() bool {
		e, err := tun.Renumerotation(ctx)
		return err == nil && !e.EnCours
	})
	for _, x := range []*boitierTunnel{a, b} {
		ip, cible := adresseTunnel(t, h, x.Rep.BoitierID)
		if cible != "" || !nouveau.Contains(netip.MustParseAddr(ip)) {
			t.Errorf("%s : ip %q, cible %q", x.Rep.Nom, ip, cible)
		}
		connecteDepuis(t, h, x.Rep.BoitierID, nouveau)
	}
	if courant, vieux, err := tun.Reseaux(ctx); err != nil || courant != nouveau || vieux != nil {
		t.Fatalf("réseaux après la renumérotation : %s %v %v", courant, vieux, err)
	}
}

// TestAgentJ1MisAJour : un boîtier appairé sans tunnel (hub du jalon 1)
// reçoit sa configuration à sa connexion quand le tunnel existe, la
// monte et revient par le tunnel.
func TestAgentJ1MisAJour(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	clinique := creerSite(t, admin, "Clinique Nord")

	b := appairerBoitierTest(t, h, codeAppairage(t, admin, "Relais-01", clinique), "relais-01")
	if b.Rep.WireGuard != nil || b.Etat.Tunnel != nil {
		t.Fatalf("appairage avec tunnel sur un hub sans tunnel : %+v", b.Rep)
	}
	id := b.Rep.BoitierID
	arreter := b.lancer(t)
	attendreAu(t, delaiEtape, "Relais-01 en ligne par l'URL publique", func() bool {
		return h.P.EnLigne(id) && h.P.Adresse(id).IsLoopback()
	})

	// Le hub passe à un tunnel ; le boîtier, redémarré, s'y connecte.
	arreter()
	attendreAu(t, delaiEtape, "Relais-01 hors ligne", func() bool { return !h.P.EnLigne(id) })
	tun := h.demarrerTunnel(t)
	b.lancer(t)

	ip, _ := adresseTunnel(t, h, id)
	attendreAu(t, delaiEtape, "Relais-01 connecté par le tunnel", func() bool {
		return h.P.EnLigne(id) && h.P.Adresse(id).String() == ip
	})
	if _, ok := tun.EtatPairs()[id]; !ok {
		t.Fatal("pair de Relais-01 absent du tunnel")
	}
	etat, ok, err := agentclient.LireEtat(filepath.Join(b.Dossier, "agent.json"))
	if err != nil || !ok || etat.Tunnel == nil || etat.Tunnel.IP != ip || etat.URLSecours != h.D.Cfg.URLAgent {
		t.Fatalf("agent.json après la mise à jour : %+v %v %v", etat, ok, err)
	}
	attendreAu(t, delaiEtape, "configuration acquittée", func() bool {
		var v int64
		h.D.DB.QueryRow(`SELECT tunnel_version FROM boitiers WHERE id = ?`, id).Scan(&v)
		return v > 0
	})
}
