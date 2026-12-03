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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// --- Hub avec tunnel ---

// portLibre rend un port local libre pour le réseau donné (« tcp », « udp »).
func portLibre(t *testing.T, reseau string) int {
	t.Helper()
	switch reseau {
	case "udp":
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).Port
	default:
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
}

// demarrerTunnel monte, comme relais-hub serve, le tunnel WireGuard du hub
// (point d'accès 127.0.0.1, port UDP libre), les listes de techniciens et
// le dossier de sauvegarde, et rend le tunnel. À appeler avant toute
// requête.
func (h *hub) demarrerTunnel(t *testing.T) *tunnel.Tunnel {
	t.Helper()
	port := portLibre(t, "udp")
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
}

var _ agent.LienWG = (*lienNetstack)(nil)

func (l *lienNetstack) Configurer(cfg agent.ConfigInterface) error {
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
	l.dev, l.pile, l.reseau = dev, pile, cfg.Adresse.Masked()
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
	File        *agent.Spool
	Client      *agentclient.Client
	TFTP, HTTP  string // adresses où les fichiers préparés sont servis
	lien        *lienNetstack
}

// appairerParTunnel appaire un boîtier avec le code, monte son tunnel
// comme « relais-agent appairer » et le sert comme « relais-agent
// service », jusqu'à la fin du test.
func appairerParTunnel(t *testing.T, h *hub, code string) *boitierTunnel {
	t.Helper()
	privee, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), h.URL, agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-07", CleWGPublique: publique, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	if rep.WireGuard == nil || rep.IPTunnel == "" {
		t.Fatalf("appairage sans tunnel : %+v", rep)
	}
	b := &boitierTunnel{Etat: agentclient.EtatDepuisAppairage(rep, privee, nil), lien: &lienNetstack{}}
	b.Etat.URLSecours = urlSecoursMorte
	b.Etat.Tunnel.URLSecours = urlSecoursMorte
	t.Cleanup(b.lien.fermer)

	maitre, esclave := ouvrirPTY(t)
	racine := t.TempDir()
	if err := os.MkdirAll(filepath.Join(racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	b.agentTest = &agentTest{Rep: rep, Dossier: t.TempDir(), maitre: maitre, reglages: make(chan agentproto.Reglages, 8)}
	go b.equipement()
	dossier := b.Dossier

	b.Tunnel = agent.NouveauTunnel(dossier, b.lien, &b.Etat)
	if err := b.Tunnel.Appliquer(*b.Etat.Tunnel); err != nil {
		t.Fatalf("tunnel : %v", err)
	}
	client := &http.Client{Transport: &http.Transport{DialContext: b.lien.composer}}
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
	if b.Fichiers, err = agent.OuvrirFichiers(dossier, client, urlFichiers, b.Etat.Jeton); err != nil {
		t.Fatal(err)
	}
	f := agent.NouveauFournisseur(agent.Config{Racine: racine, DossierEtat: dossier, Vitesse: 9600, Tunnel: b.Tunnel, Fichiers: b.Fichiers}, &b.Etat)

	ctx, annuler := context.WithCancel(context.Background())
	b.TFTP = fmt.Sprintf("127.0.0.1:%d", portLibre(t, "udp"))
	b.HTTP = fmt.Sprintf("127.0.0.1:%d", portLibre(t, "tcp"))
	var services sync.WaitGroup
	services.Add(2)
	go func() {
		defer services.Done()
		if err := agent.ServirTFTP(ctx, b.TFTP, b.Fichiers, filepath.Join(dossier, agent.DossierDepots)); err != nil {
			t.Errorf("TFTP : %v", err)
		}
	}()
	go func() {
		defer services.Done()
		if err := agent.ServirHTTP(ctx, b.HTTP, b.Fichiers); err != nil {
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
	go f.Surveiller(ctx, changements)
	c := &agentclient.Client{
		URLAgent:    b.Etat.URLAgent,
		Jeton:       b.Etat.Jeton,
		URLs:        b.Tunnel.URLs,
		HTTP:        client,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-07") },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: f,
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(dossier, r) },
		SurConnecte: func(envoyer func(agentproto.Message) error) { b.File.Vider(envoyer) },
		Log:         log.New(journalTest{t}, "agent: ", 0),
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel:          func(m agentproto.Message) error { return b.Tunnel.Gerer(m, c.Envoyer) },
		agentproto.TTechniciens:     func(m agentproto.Message) error { return b.Techniciens.Gerer(m, c.Envoyer) },
		agentproto.TFichierPreparer: func(m agentproto.Message) error { return b.Fichiers.Gerer(ctx, m, c.Envoyer, signaler) },
	}
	b.Client = c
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
			t.Error("l'agent ne s'arrête pas")
		}
		services.Wait()
	})
	return b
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
	const pinLea = "583920"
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
	attendre(t, "configuration du tunnel acquittée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND tunnel_version > 0`, id) == 1
	})
	attendre(t, "Relais-07 en ligne", func() bool { return h.P.EnLigne(id) })
	attendre(t, "console1 de Relais-07 signalée", func() bool {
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
	attendre(t, "Léa dans la liste du boîtier", func() bool {
		for _, tech := range b.Techniciens.Liste() {
			if tech.Identifiant == identifiant {
				return true
			}
		}
		return false
	})
	quand := time.Now()
	if mt, err := agent.EntrerTechnicien(b.Dossier, identifiant, "111222", "ssh", quand); err != nil || mt.Action != "refus" {
		t.Fatalf("mauvais PIN : %+v %v", mt, err)
	}
	mt, err := agent.EntrerTechnicien(b.Dossier, identifiant, pinLea, "ssh", quand.Add(time.Second))
	if err != nil || mt.Action != "entree" || mt.Nom != "Léa" {
		t.Fatalf("bon PIN : %+v %v", mt, err)
	}
	// La file part comme dans relais-agent : à la connexion, puis
	// périodiquement ; hors ligne, elle attend.
	attendre(t, "entrée de Léa au journal du hub", func() bool {
		b.File.Vider(b.Client.Envoyer)
		return compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'journal.technician_mode_on' AND acteur = 'Léa' AND boitier_id = ?`, id) == 1
	})

	// Terminal par le tunnel, après revalidation.
	ouvrirConsole(t, h, admin, b.agentTest, "show version")

	// Bibliothèque → boîtier : téléchargé par le tunnel, servi en TFTP et
	// en HTTP à l'identique.
	r = exiger(t, "dossier", admin.post("/library/folders", url.Values{"parent": {""}, "nom": {"Images Cisco"}}), http.StatusSeeOther)
	dossier := idDans(t, r.Location, "folder=")
	contenu := bytes.Repeat([]byte("image IOS de test\n"), 300)
	const nom = "c2960-test.bin"
	r = exiger(t, "envoi", admin.envoyer("/library/files",
		[][2]string{{"dossier", strconv.FormatInt(dossier, 10)}, {"type", "Image système"}}, "fichier", nom, contenu), http.StatusSeeOther)
	fichier := idDans(t, exiger(t, "dossier après envoi", admin.get(r.Location), http.StatusOK).Corps, "/library/files/")
	exiger(t, "préparation sur le boîtier", admin.post(fmt.Sprintf("/library/files/%d/send", fichier), url.Values{
		"boitier": {strconv.FormatInt(id, 10)}, "duree": {"2"},
	}), http.StatusSeeOther)
	attendre(t, "fichier servi par le boîtier", func() bool { _, ok := b.Fichiers.Servi(nom, time.Now()); return ok })
	attendu := sha512.Sum512(contenu)
	if lu := lireTFTP(t, b.TFTP, nom); sha512.Sum512(lu) != attendu {
		t.Fatalf("TFTP : %d octets, empreinte différente", len(lu))
	}
	res, err := http.Get("http://" + b.HTTP + "/" + nom)
	if err != nil {
		t.Fatal(err)
	}
	lu, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || sha512.Sum512(lu) != attendu {
		t.Fatalf("HTTP : %d, %d octets, %v", res.StatusCode, len(lu), err)
	}
	attendre(t, "fichier prêt dans la page du hub", func() bool {
		return strings.Contains(admin.get(fmt.Sprintf("/library/files/%d", fichier)).Corps, `<i class="dot ok"></i>Relais-07`)
	})

	// Sauvegarde (relais-hub backup), téléchargée après revalidation,
	// restaurée dans un second dossier, sur lequel un hub redémarre.
	a, err := sauvegardes.Creer(ctx, h.D, sauvegardes.LigneDeCommande)
	if err != nil {
		t.Fatal(err)
	}
	exiger(t, "archive sans revalidation", admin.get("/settings/storage/archives/"+a.Nom), http.StatusForbidden)
	r = exiger(t, "archive", admin.get("/settings/storage/archives/"+a.Nom+"?elevation="+url.QueryEscape(admin.elever())), http.StatusOK)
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
	attendre(t, "Relais-07 hors ligne", func() bool { return !h.P.EnLigne(id) })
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
