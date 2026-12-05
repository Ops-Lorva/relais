package integration

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/distant"
	agentoutils "github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/bastion"
)

// --- Boîtier du jalon 4, en secours ---

// pcapFactice est le contenu de la capture « prise » par le faux dumpcap.
var pcapFactice = []byte("\x0a\x0d\x0d\x0a capture factice du banc du jalon 4")

// boitierSecours est un boîtier joint par le seul WebSocket du hub (aucun
// tunnel) : vrai fournisseur (console sur un pseudo-terminal, shell), vrai
// client, vrais outils branchés par distant.Brancher ; seules les
// commandes ping et dumpcap sont jouées par le test, et le flux tcp mène
// au faux sshd du test au lieu de 127.0.0.1:22.
type boitierSecours struct {
	*agentTest
	Etat   agentclient.EtatLocal
	client *agentclient.Client
}

func lancerBoitierSecours(t *testing.T, urlHub, code, sshd string) *boitierSecours {
	t.Helper()
	privee, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), urlHub, true, agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-09", CleWGPublique: pub, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	maitre, esclave := ouvrirPTY(t)
	racine := t.TempDir()
	if err := os.MkdirAll(filepath.Join(racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	b := &boitierSecours{
		agentTest: &agentTest{Rep: rep, Dossier: t.TempDir(), maitre: maitre, reglages: make(chan agentproto.Reglages, 8)},
		Etat:      agentclient.EtatDepuisAppairage(rep, privee, nil),
	}
	go b.equipement()
	chemin := filepath.Join(b.Dossier, "agent.json")
	if err := agentclient.EcrireEtat(chemin, b.Etat); err != nil {
		t.Fatal(err)
	}

	etat := b.Etat
	f := agent.NouveauFournisseur(agent.Config{Racine: racine, DossierEtat: b.Dossier, Vitesse: 9600, SocketShell: serviceShell(t)}, &etat)
	ctx, annuler := context.WithCancel(context.Background())
	changements := make(chan struct{}, 1)
	surveille := make(chan struct{})
	go func() { defer close(surveille); f.Surveiller(ctx, changements) }()
	c := &agentclient.Client{
		URLAgent:    etat.URLAgent,
		Jeton:       etat.Jeton,
		CheminEtat:  chemin,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-09") },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: fournisseurSecours{Fournisseur: f, sshd: sshd},
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(b.Dossier, r) },
		Log:         log.New(journalTest{t}, "agent: ", 0),
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{}
	// Place libre fixe : la capture ne dépend pas du remplissage du disque
	// qui porte TMPDIR (refus sous 10 % libres).
	place := func(string) (uint64, uint64, error) { return 50, 100, nil }
	distant.Brancher(c, agentoutils.NouveauAvecPlace(b.Dossier, commandesFaussesJ4{}, place), nil, func() string { return etat.URLAgent })
	b.client = c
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
		select {
		case <-surveille:
		case <-time.After(echeance(t)):
			t.Error("la surveillance des ports ne s'arrête pas")
		}
	})
	return b
}

// fournisseurSecours est le fournisseur de l'agent ; seul un flux tcp
// vers agentproto.CibleSSH (toute autre cible refusée, comme l'agent)
// joint le faux sshd du test : le port 22 local n'est pas à nous.
type fournisseurSecours struct {
	*agent.Fournisseur
	sshd string
}

func (f fournisseurSecours) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if o.Type != agentproto.TypeTCP {
		return f.Fournisseur.Ouvrir(ctx, o)
	}
	if o.Cible != agentproto.CibleSSH {
		return nil, agent.ErrCibleRefusee
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", f.sshd)
	if err != nil {
		return nil, err
	}
	return fluxTCPTest{c}, nil
}

type fluxTCPTest struct{ net.Conn }

func (fluxTCPTest) Taille(cols, lignes int) error { return nil }
func (fluxTCPTest) Break() error                  { return nil }

// commandesFaussesJ4 joue ping et dumpcap pour les outils du boîtier,
// sans privilège : quatre réponses pour ping, pcapFactice écrit dans le
// fichier -w pour dumpcap. Toute autre commande échoue.
type commandesFaussesJ4 struct{}

func (commandesFaussesJ4) Lancer(_ context.Context, nom string, _ ...string) ([]byte, error) {
	return nil, fmt.Errorf("%s : absent du banc", nom)
}

func (commandesFaussesJ4) Demarrer(_ context.Context, sortie func(string), nom string, args ...string) (agentoutils.Processus, error) {
	var lignes []string
	switch nom {
	case "ping":
		cible := args[len(args)-1]
		lignes = append(lignes, "PING "+cible+" 56(84) bytes of data.")
		for i := 1; i <= 4; i++ {
			lignes = append(lignes, fmt.Sprintf("64 bytes from %s: icmp_seq=%d ttl=64 time=0.%d ms", cible, i, i))
		}
	case "dumpcap":
		w := ""
		for i, a := range args {
			if a == "-w" && i+1 < len(args) {
				w = args[i+1]
			}
		}
		if err := os.WriteFile(w, pcapFactice, 0o640); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%s : absent du banc", nom)
	}
	p := &processusFauxJ4{fini: make(chan struct{})}
	go func() {
		defer close(p.fini)
		for _, l := range lignes {
			sortie(l)
		}
	}()
	return p, nil
}

type processusFauxJ4 struct{ fini chan struct{} }

func (p *processusFauxJ4) Interrompre() error { return nil }
func (p *processusFauxJ4) Attendre() error    { <-p.fini; return nil }

// --- Faux sshd et rebond ---

// fauxSSHDJ4 tient le rôle du sshd du boîtier : bannière, puis écho.
func fauxSSHDJ4(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if _, err := io.WriteString(c, "SSH-2.0-FauxSSHD\r\n"); err != nil {
					return
				}
				io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

// rebondJ4 est un rebond ssh -J ouvert par le poste d'un technicien.
type rebondJ4 struct {
	conn   net.Conn
	lignes chan string // fermé à la fin du rebond
}

func ouvrirRebond(t *testing.T, adresse string, cleHote ssh.PublicKey, utilisateur string, cle ssh.Signer, boitier string) *rebondJ4 {
	t.Helper()
	client, err := ssh.Dial("tcp", adresse, &ssh.ClientConfig{
		User:            utilisateur,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(cle)},
		HostKeyCallback: ssh.FixedHostKey(cleHote),
		Timeout:         delaiEtape,
	})
	if err != nil {
		t.Fatalf("connexion au bastion : %v", err)
	}
	t.Cleanup(func() { client.Close() })
	conn, err := client.Dial("tcp", boitier+":22")
	if err != nil {
		t.Fatalf("rebond vers %s : %v", boitier, err)
	}
	// Un canal direct-tcpip n'a pas d'échéance de lecture : un lecteur à
	// part.
	r := &rebondJ4{conn: conn, lignes: make(chan string, 16)}
	go func() {
		defer close(r.lignes)
		br := bufio.NewReader(conn)
		for {
			l, err := br.ReadString('\n')
			if err != nil {
				return
			}
			r.lignes <- l
		}
	}()
	return r
}

func (r *rebondJ4) ligne(t *testing.T) string {
	t.Helper()
	select {
	case l, ok := <-r.lignes:
		if !ok {
			t.Fatal("rebond fermé")
		}
		return l
	case <-time.After(delaiEtape):
		t.Fatal("rien lu sur le rebond")
		return ""
	}
}

// ferme dit si le rebond est fermé, en vidant ce qui reste.
func (r *rebondJ4) ferme() bool {
	for {
		select {
		case _, ok := <-r.lignes:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

// --- Navigateur ---

// ouvrirShell ouvre le shell du boîtier dans le navigateur ; elevation
// vide : sans jeton d'élévation.
func (n *navigateur) ouvrirShell(boitierID int64, elevation string) (*terminal, *http.Response, error) {
	u := "ws" + strings.TrimPrefix(n.base, "http") + fmt.Sprintf("/ws/terminal?device=%d&type=shell&cols=80&rows=24", boitierID)
	o := &websocket.DialOptions{HTTPClient: n.client}
	if elevation != "" {
		o.Subprotocols = []string{"relais", "relais.elevation." + elevation}
	}
	ctx, annuler := context.WithTimeout(context.Background(), delaiEtape)
	defer annuler()
	ws, res, err := websocket.Dial(ctx, u, o)
	if err != nil {
		return nil, res, err
	}
	tm := &terminal{t: n.t, ws: ws, lu: make(chan struct{}, 1)}
	n.t.Cleanup(func() { ws.CloseNow() })
	go tm.lire()
	return tm, res, nil
}

func (tm *terminal) ferme() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.fin
}

// lancerOutil lance un outil depuis la fiche et rend l'ID de l'exécution.
func lancerOutil(t *testing.T, n *navigateur, boitierID int64, outil string, f url.Values) string {
	t.Helper()
	base := fmt.Sprintf("/devices/%d/tools/runs/", boitierID)
	r := exiger(t, outil, n.post(fmt.Sprintf("/devices/%d/tools/%s", boitierID, outil), f), http.StatusSeeOther)
	if !strings.HasPrefix(r.Location, base) || len(r.Location) == len(base) {
		t.Fatalf("%s renvoie vers %q", outil, r.Location)
	}
	return strings.TrimPrefix(r.Location, base)
}

func cleSSHJ4(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestToutParLeSecours : jalon 4 de bout en bout sur un hub sans tunnel
// (RELAIS_WG_ENDPOINT vide), le boîtier joint par le seul WebSocket de
// secours. Shell refusé sans élévation, ouvert après ; rebond SSH par le
// bastion jusqu'au sshd du boîtier ; ping et capture lancés depuis le hub,
// la capture téléchargée ; boîtier déplacé vers un site que la
// technicienne ne voit pas → console, shell et rebond fermés.
func TestToutParLeSecours(t *testing.T) {
	var iface string
	if l := agentoutils.Interfaces(); len(l) > 0 {
		iface = l[0]
	} else {
		t.Skip("aucune interface à capturer")
	}
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.D.Cfg.WGEndpoint != "" || h.D.Tunnel != nil {
		t.Fatal("hub avec tunnel")
	}
	ctx, arreter := context.WithCancel(context.Background())
	t.Cleanup(arreter)
	acces.Demarrer(ctx, h.D)
	bas, err := bastion.NouveauServeur(ctx, h.D)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	servi := make(chan struct{})
	go func() { defer close(servi); bas.Servir(ctx, ln) }()
	acces.Enregistrer(bas)
	t.Cleanup(func() {
		acces.Retirer(bas)
		arreter()
		<-servi
	})

	admin := installer(t, h)
	atelier := creerSite(t, admin, "Atelier Sud")
	ailleurs := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Léa", atelier)
	cle := cleSSHJ4(t)
	exiger(t, "clé SSH de Léa", lea.post("/profile/keys", url.Values{
		"nom": {"poste"}, "cle": {strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cle.PublicKey()))) + " lea@poste"},
	}), http.StatusOK)

	// Boîtier appairé sans tunnel : il ne connaît que l'URL publique.
	b := lancerBoitierSecours(t, h.URL, codeAppairage(t, admin, "Relais-09", atelier), fauxSSHDJ4(t))
	if b.Etat.Tunnel != nil || b.Etat.URLSecours != h.D.Cfg.URLAgent || b.Etat.URLAgent != h.D.Cfg.URLAgent {
		t.Fatalf("état local : tunnel %v, secours %q, agent %q", b.Etat.Tunnel, b.Etat.URLSecours, b.Etat.URLAgent)
	}
	id := b.Rep.BoitierID
	attendre(t, "Relais-09 en ligne", func() bool { return h.P.EnLigne(id) })
	attendre(t, "console1 et "+iface+" signalées", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id) == 1 &&
			compter(t, h, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND reseau_json LIKE ?`, id, `%"`+iface+`"%`) == 1
	})

	// Console série, pour vérifier sa fermeture au déplacement.
	console, _, err := lea.ouvrirTerminal(id, "console1")
	if err != nil {
		t.Fatalf("console : %v", err)
	}
	console.taper("show clock\r")
	attendre(t, "SW# dans la console", func() bool { return strings.Contains(console.Sortie(), "SW#") })

	// Shell : refusé sans élévation, ouvert après.
	if _, res, err := lea.ouvrirShell(id, ""); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("shell sans élévation : %v %v", res, err)
	}
	shell, _, err := lea.ouvrirShell(id, lea.elever())
	if err != nil {
		t.Fatalf("shell : %v", err)
	}
	shell.taper("echo relais-$((6*7))\r")
	attendre(t, "sortie du shell", func() bool { return strings.Contains(shell.Sortie(), "relais-42") })

	// Rebond SSH : ssh -J lea@hub relais-09, chiffré de bout en bout ;
	// ici, la bannière et l'écho du faux sshd.
	rebond := ouvrirRebond(t, ln.Addr().String(), bas.CleHote(), "léa@exemple.test", cle, "relais-09")
	if l := rebond.ligne(t); !strings.HasPrefix(l, "SSH-2.0-FauxSSHD") {
		t.Fatalf("bannière : %q", l)
	}
	if _, err := io.WriteString(rebond.conn, "écho\n"); err != nil {
		t.Fatal(err)
	}
	if l := rebond.ligne(t); l != "écho\n" {
		t.Fatalf("écho : %q", l)
	}
	attendre(t, "rebond au journal", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM rebonds_ssh WHERE boitier_id = ? AND fin IS NULL`, id) == 1
	})

	// Ping depuis le hub, sans élévation.
	ping := lancerOutil(t, lea, id, agentproto.OutilPing, url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	attendre(t, "ping fini", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM outils_executions WHERE id = ? AND fini_le IS NOT NULL`, ping) == 1
	})
	r := exiger(t, "résultat du ping", lea.get(fmt.Sprintf("/devices/%d/tools/runs/%s", id, ping)), http.StatusOK)
	if !strings.Contains(r.Corps, "icmp_seq=4") {
		t.Fatalf("résultat du ping :\n%s", extrait(r.Corps))
	}

	// Capture : élévation exigée pour la lancer et la télécharger ; déposée
	// par le boîtier, téléchargée depuis le hub.
	capture := url.Values{"interface": {iface}, "duree": {"30"}}
	if r := lea.post(fmt.Sprintf("/devices/%d/tools/capture", id), capture); r.Code != http.StatusForbidden {
		t.Fatalf("capture sans élévation : %d", r.Code)
	}
	capture.Set("elevation", lea.elever())
	run := lancerOutil(t, lea, id, agentproto.OutilCapture, capture)
	attendre(t, "capture déposée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM outils_executions x JOIN captures c ON c.outil_id = x.id
			WHERE x.id = ? AND x.fini_le IS NOT NULL AND IFNULL(x.erreur, '') = ''`, run) == 1
	})
	if r := lea.get(fmt.Sprintf("/devices/%d/tools/runs/%s/capture", id, run)); r.Code != http.StatusForbidden {
		t.Fatalf("téléchargement sans élévation : %d", r.Code)
	}
	r = exiger(t, "téléchargement", lea.post(fmt.Sprintf("/devices/%d/tools/runs/%s/capture", id, run), url.Values{"elevation": {lea.elever()}}), http.StatusOK)
	if r.Corps != string(pcapFactice) {
		t.Fatalf("capture téléchargée : %q", r.Corps)
	}
	if l, _ := filepath.Glob(filepath.Join(b.Dossier, agentoutils.DossierCaptures, "*.envoye")); len(l) != 1 {
		t.Fatalf("captures marquées envoyées : %v", l)
	}

	// Relais-09 part vers un site que Léa ne voit pas : tout se ferme.
	exiger(t, "déplacement", admin.post(fmt.Sprintf("/devices/%d/site", id), url.Values{"site_id": {strconv.FormatInt(ailleurs, 10)}}), http.StatusSeeOther)
	attendre(t, "console, shell et rebond fermés", func() bool {
		return console.ferme() && shell.ferme() && rebond.ferme()
	})
	attendre(t, "rebond clos au journal", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM rebonds_ssh WHERE boitier_id = ? AND fin IS NOT NULL`, id) == 1
	})
	if _, res, err := lea.ouvrirShell(id, lea.elever()); err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("shell après le déplacement : %v %v", res, err)
	}
}

// serviceShell tient le rôle de relais-shell.socket : chaque connexion au
// socket est servie par agent.ServirShell, comme « relais-agent
// shell-pty ». Rend le chemin du socket.
func serviceShell(t *testing.T) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "shell.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	dossier := t.TempDir()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go agent.ServirShell(c, dossier)
		}
	}()
	return socket
}
