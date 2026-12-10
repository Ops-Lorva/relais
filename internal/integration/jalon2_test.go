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

// --- Hub with tunnel ---

// portUDPLibre returns a free local UDP port. Drawn then released:
// another test can take it before listening. It now only serves for the
// hub's WireGuard port, which tunnel.Demarrer opens itself from the
// configuration (the chosen port is not read back).
func portUDPLibre(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// demarrerTunnel mounts, like relais-hub serve, the hub's WireGuard
// tunnel (endpoint 127.0.0.1, free UDP port), the technician lists and
// the backup folder, and returns the tunnel. To be called before any
// request.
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

// --- Box reached through the tunnel ---

// lienNetstack is the test box's relais0 interface: wireguard-go on a
// netstack stack, in user space, without privileges.
type lienNetstack struct {
	mu     sync.Mutex
	dev    *device.Device
	pile   *netstack.Net
	reseau netip.Prefix
	cfg    agent.ConfigInterface
}

var _ agent.LienWG = (*lienNetstack)(nil)

// Configurer is idempotent like the kernel interface: an identical
// configuration keeps the device and the open connections; another (new
// address) replaces the stack, which cuts the connections, like the
// kernel when the address changes.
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

// composer reaches the tunnel network's addresses through the netstack
// stack, and the others through the system.
func (l *lienNetstack) composer(ctx context.Context, reseau, adresse string) (net.Conn, error) {
	l.mu.Lock()
	pile, prefixe := l.pile, l.reseau
	l.mu.Unlock()
	if ap, err := netip.ParseAddrPort(adresse); err == nil && pile != nil && prefixe.Contains(ap.Addr()) {
		return pile.DialContext(ctx, reseau, adresse)
	}
	return (&net.Dialer{}).DialContext(ctx, reseau, adresse)
}

// urlSecoursMorte replaces the public URL handed to the box: nothing
// answers there, it can only reach the hub through the tunnel.
const urlSecoursMorte = "ws://127.0.0.1:1/agent/v1"

// boitierTunnel is the milestone 2 test box: console on a pseudo-terminal
// (agentTest), netstack tunnel, technicians, event queue and files served
// over TFTP and HTTP on 127.0.0.1.
type boitierTunnel struct {
	*agentTest
	Etat        agentclient.EtatLocal
	Tunnel      *agent.Tunnel
	Techniciens *agent.Techniciens
	Fichiers    *agent.Fichiers
	Fenetres    *fenetres.Fenetres // TFTP drops expected; nil: none
	File        *agent.Spool
	Client      *agentclient.Client
	TFTP, HTTP  string // addresses where the prepared files are served, chosen by lancer
	Arreter     func() // stops the agent launched by lancer
	lien        *lienNetstack
	racine      string
	http        *http.Client
}

// appairerParTunnel pairs a box with the code, mounts its tunnel like
// "relais-agent appairer" and serves it like "relais-agent service",
// until the end of the test. Its fallback URL does not answer: it only
// reaches the hub through the tunnel.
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

// appairerBoitierTest pairs a box with the code and prepares its state
// (tunnel not mounted, agent not launched: see lancer).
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
	// Bench over http://: like "relais-agent appairer --insecure-http".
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
	// Like relais-agent's urlFichiers: the tunnel if it is active, otherwise
	// the fallback.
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

// lancer serves the box like "relais-agent service" until the returned
// function is called, or the end of the test: stopping then relaunching
// it plays a box switched off then on again.
func (b *boitierTunnel) lancer(t *testing.T) (arreter func()) {
	t.Helper()
	dossier := b.Dossier
	f := agent.NouveauFournisseur(agent.Config{Racine: b.racine, DossierEtat: dossier, Vitesse: 9600, Tunnel: b.Tunnel, Fichiers: b.Fichiers}, &b.Etat)
	ctx, annuler := context.WithCancel(context.Background())
	var services sync.WaitGroup
	services.Add(3)
	// TFTP: port chosen by the system at the first opening, taken up as is
	// when the box is relaunched. A port drawn then released before listening
	// could be taken in the meantime by another test.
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
	// HTTP: same rule as TFTP.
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
		// Fallback tried again quickly: the tests do not last 5 min.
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

// lireTFTP reads nom over TFTP (RFC 1350, 512-byte blocks, without
// options) like a network device.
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

// delaiEtape bounds each wait of the journey: under load, a step takes a
// few seconds; beyond that, the test fails naming the step instead of
// hanging until the binary's deadline.
const delaiEtape = 45 * time.Second

// attendreAu polls cond until delai of time during which the test process
// has run. A 20 ms sleep that lasts more than a second says the process
// was frozen (saturated machine, exhausted memory): the step, which runs
// in the same process, could not progress either, that time is not
// counted. A step that lingers while the process runs stays bounded to
// delai.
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

// TestBoutEnBoutJalon2 goes through milestone 2: wizard and two-factor
// authentication of the admin, invitation of a technician and her PIN,
// pairing of a box that only reaches the hub through the WireGuard
// tunnel, entry into technician mode on the box, terminal after
// revalidation, library file prepared on the box then read over TFTP and
// HTTP, backup downloaded and restored in a second hub, and revocation
// that cuts the box and removes its peer.
func TestBoutEnBoutJalon2(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	tun := h.demarrerTunnel(t)
	ctx := context.Background()

	// Complete wizard: account, TOTP, tunnel network, Wi‑Fi.
	admin := installer(t, h)
	if r := exiger(t, "réseau du tunnel", admin.get("/settings/network"), http.StatusOK); !strings.Contains(r.Corps, "10.77.0.0/24") {
		t.Fatalf("réseau du tunnel absent :\n%s", extrait(r.Corps))
	}
	clinique := creerSite(t, admin, "Clinique Nord")

	// Invitation, TOTP registration, then chosen PIN (revalidation required).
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

	// Pairing: the box receives its WireGuard config and only reaches the
	// hub through the tunnel (the fallback URL does not answer).
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{
		"nom": {"Relais-07"}, "site_id": {strconv.FormatInt(clinique, 10)},
	}), http.StatusOK)
	b := appairerParTunnel(t, h, codeAffiche(t, r.Corps))
	id := b.Rep.BoitierID
	// At its first connection, the box receives the current version of its
	// configuration (tunnel message), acknowledges it and reconnects.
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

	// Technician list received at connection; entry into technician mode on
	// the box, refusal of a wrong PIN, name in the log.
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
	// The queue goes out as in relais-agent: at connection, then
	// periodically; offline, it waits.
	attendreAu(t, delaiEtape, "entrée de Léa au journal du hub", func() bool {
		b.File.Vider(b.Client.Envoyer)
		return compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'journal.technician_mode_on' AND acteur = 'Léa' AND boitier_id = ?`, id) == 1
	})

	// Terminal through the tunnel, after revalidation.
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

	// Library → box: downloaded through the tunnel, served over TFTP and HTTP
	// identically.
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

	// Backup (relais-hub backup), downloaded after revalidation, restored in
	// a second folder, on which a hub restarts.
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

	// Revocation: connection closed, peer removed, no coming back.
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

// compter returns the result of a COUNT(*) query on the hub's database.
func compter(t *testing.T, h *hub, requete string, args ...any) int {
	t.Helper()
	var n int
	if err := h.D.DB.QueryRow(requete, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// codeAppairage creates through the add page a code for box nom.
func codeAppairage(t *testing.T, admin *navigateur, nom string, siteID int64) string {
	t.Helper()
	r := exiger(t, "code d'appairage de "+nom, admin.post("/devices/new", url.Values{
		"nom": {nom}, "site_id": {strconv.FormatInt(siteID, 10)},
	}), http.StatusOK)
	return codeAffiche(t, r.Corps)
}

// adresseTunnel reads the box's tunnel address in the database and its
// renumbering target ("" if none).
func adresseTunnel(t *testing.T, h *hub, id int64) (ip, cible string) {
	t.Helper()
	if err := h.D.DB.QueryRow(`SELECT IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, '') FROM boitiers WHERE id = ?`, id).Scan(&ip, &cible); err != nil {
		t.Fatal(err)
	}
	return ip, cible
}

// connecteDepuis waits for the box online, connected from an address of
// network p.
func connecteDepuis(t *testing.T, h *hub, id int64, p netip.Prefix) {
	t.Helper()
	attendreAu(t, delaiEtape, fmt.Sprintf("boîtier %d connecté depuis %s", id, p), func() bool {
		return h.P.EnLigne(id) && p.Contains(h.P.Adresse(id))
	})
}

// TestRenumerotationBoitierHorsLigne: the tunnel network changes while a
// box is switched off; the online box switches at once, the other on its
// return, and the renumbering finishes with both.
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

	// The online box switches alone; the other is still awaited.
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

	// Switched on again, it reaches the hub through the old network, receives
	// its new address and comes back through the new one.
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

// TestAgentJ1MisAJour: a box paired without a tunnel (milestone 1 hub)
// receives its configuration at its connection when the tunnel exists,
// mounts it and comes back through the tunnel.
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

	// The hub switches to a tunnel; the box, restarted, connects to it.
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
