package console

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// Secrets des tests : aucun ne doit ressortir ailleurs que vers le faux
// équipement (navigateur, enregistrement, journal, journaux du hub).
const (
	utilisateurSSH = "admin"
	mdpSSH         = "mdp-ios-Xq7"
	enableSSH      = "enable-secret-Kp3"
)

// fauxSSHD est un équipement SSH en mémoire : utilisateur admin, mot de
// passe mdpSSH ou clé autorisée ; une fois le shell ouvert, il répond par
// son invite à chaque retour chariot, sans écho après « enable » (comme
// IOS à « Password: »), et « exit » ferme la session.
type fauxSSHD struct {
	t      *testing.T
	invite string
	cle    ssh.Signer // clé d'hôte
	config func(*ssh.ServerConfig)
	muet   bool // n'envoie rien : la poignée de main n'aboutit jamais

	mu         sync.Mutex
	autorisee  ssh.PublicKey
	mdps       []string // mots de passe reçus
	clesEssaye int
	pty        [2]int // colonnes, lignes demandées
	tailles    [][2]int
	recu       bytes.Buffer
	algos      ssh.NegotiatedAlgorithms
	conns      []net.Conn
	actives    int // connexions en cours
}

func signataire(t *testing.T) ssh.Signer {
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

func nouveauFauxSSHD(t *testing.T) *fauxSSHD {
	return &fauxSSHD{t: t, invite: "rtr-wan-01#", cle: signataire(t)}
}

// texteCle rend une clé publique au format authorized_keys, sans fin de
// ligne, comme la retient le hub.
func texteCle(p ssh.PublicKey) string { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(p))) }

// connecter rend le côté hub d'une connexion servie par le faux sshd, par
// une vraie connexion tcp locale (net.Pipe, sans tampon, bloquerait
// l'échange des versions, écrites des deux côtés à la fois).
func (s *fauxSSHD) connecter() (agentproto.Flux, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	acceptee := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			acceptee <- nil
			return
		}
		acceptee <- c
	}()
	hub, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, err
	}
	equipement := <-acceptee
	if equipement == nil {
		hub.Close()
		return nil, errors.New("faux sshd : accept")
	}
	s.mu.Lock()
	s.conns = append(s.conns, equipement)
	s.actives++
	s.mu.Unlock()
	go func() {
		defer func() {
			equipement.Close()
			s.mu.Lock()
			s.actives--
			s.mu.Unlock()
		}()
		s.servir(equipement)
	}()
	return &fluxTCPFaux{Conn: hub}, nil
}

// couper coupe toutes les connexions comme un agent qui disparaît.
func (s *fauxSSHD) couper() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		c.Close()
	}
}

func (s *fauxSSHD) servir(c net.Conn) {
	if s.muet {
		io.Copy(io.Discard, c)
		return
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(m ssh.ConnMetadata, mdp []byte) (*ssh.Permissions, error) {
			s.mu.Lock()
			s.mdps = append(s.mdps, string(mdp))
			s.mu.Unlock()
			if m.User() == utilisateurSSH && string(mdp) == mdpSSH {
				return nil, nil
			}
			return nil, errors.New("refusé")
		},
		PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.clesEssaye++
			if m.User() == utilisateurSSH && s.autorisee != nil && bytes.Equal(k.Marshal(), s.autorisee.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("refusée")
		},
	}
	cfg.AddHostKey(s.cle)
	if s.config != nil {
		s.config(cfg)
	}
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	s.mu.Lock()
	s.algos = sc.Conn.(ssh.AlgorithmsConnMetadata).Algorithms()
	s.mu.Unlock()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, requetes, err := nch.Accept()
		if err != nil {
			return
		}
		go s.session(ch, requetes)
	}
}

func (s *fauxSSHD) session(ch ssh.Channel, requetes <-chan *ssh.Request) {
	defer ch.Close()
	shell := make(chan struct{})
	go func() {
		for r := range requetes {
			switch r.Type {
			case "pty-req":
				var p struct {
					Term                 string
					Cols, Lignes, LP, HP uint32
					Modes                string
				}
				ssh.Unmarshal(r.Payload, &p)
				s.mu.Lock()
				s.pty = [2]int{int(p.Cols), int(p.Lignes)}
				s.mu.Unlock()
				r.Reply(true, nil)
			case "window-change":
				var p struct{ Cols, Lignes, LP, HP uint32 }
				ssh.Unmarshal(r.Payload, &p)
				s.mu.Lock()
				s.tailles = append(s.tailles, [2]int{int(p.Cols), int(p.Lignes)})
				s.mu.Unlock()
			case "shell":
				r.Reply(true, nil)
				close(shell)
			default:
				if r.WantReply {
					r.Reply(false, nil)
				}
			}
		}
	}()
	<-shell
	io.WriteString(ch, "\r\n"+s.invite)
	var ligne []byte
	sansEcho := false
	b := make([]byte, 256)
	for {
		n, err := ch.Read(b)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.recu.Write(b[:n])
		s.mu.Unlock()
		for _, c := range b[:n] {
			if c != '\r' {
				ligne = append(ligne, c)
				if !sansEcho {
					ch.Write([]byte{c})
				}
				continue
			}
			l := string(ligne)
			ligne = ligne[:0]
			switch {
			case l == "exit":
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Statut uint32 }{0}))
				return
			case l == "enable":
				io.WriteString(ch, "\r\nPassword: ")
				sansEcho = true
			default:
				sansEcho = false
				io.WriteString(ch, "\r\n"+s.invite)
			}
		}
	}
}

func (s *fauxSSHD) etat() (mdps []string, cles int, pty [2]int, tailles [][2]int, recu string, actives int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.mdps), s.clesEssaye, s.pty, slices.Clone(s.tailles), s.recu.String(), s.actives
}

// fluxTCPFaux est le flux tcp de l'agent vers l'équipement ; raison, si
// posée, est rendue comme par la passerelle (boîtier déconnecté).
type fluxTCPFaux struct {
	net.Conn
	mu     sync.Mutex
	raison string
}

func (*fluxTCPFaux) Taille(int, int) error { return nil }
func (*fluxTCPFaux) Break() error          { return nil }
func (f *fluxTCPFaux) Raison() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.raison
}

// brancherSSHD : chaque flux tcp demandé au boîtier mène au faux sshd ;
// les demandes sont gardées dans b.demandes. erreur, si non nil, refuse
// l'ouverture (équipement injoignable).
func brancherSSHD(t *testing.T, b *banc, s *fauxSSHD, erreur error) {
	t.Helper()
	fa := b.d.Agents.(*apptest.FauxAgents)
	precedent := fa.Flux
	fa.Flux = func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		if o.Type != agentproto.TypeTCP {
			return precedent(boitierID, o)
		}
		b.mu.Lock()
		b.ouvert++
		b.demandes = append(b.demandes, o)
		b.mu.Unlock()
		if erreur != nil {
			return nil, erreur
		}
		return s.connecter()
	}
}

// demandesTCP rend les cibles des flux tcp demandés.
func (b *banc) demandesTCP() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var l []string
	for _, d := range b.demandes {
		if d.Type == agentproto.TypeTCP {
			l = append(l, d.Cible)
		}
	}
	return l
}

// bancSSH : boîtier 1 (agent 0.7.0, site 1) avec 192.0.2.10 déclarée ;
// identifiant « Accès IOS » du site 1 (utilisateur et mot de passe),
// « Clé IOS » (utilisateur et clé privée autorisée par le faux sshd),
// « Autre site » du site 2. Rend le faux sshd branché.
func bancSSH(t *testing.T) (*banc, *fauxSSHD) {
	t.Helper()
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	s := nouveauFauxSSHD(t)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blocPEM, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	cleClient, _ := ssh.NewSignerFromKey(priv)
	s.autorisee = cleClient.PublicKey()
	sceller := func(v string) []byte {
		c, err := b.d.Cles.Sceller([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, q := range []struct {
		id         int64
		nom        string
		site       int64
		user, mdp  []byte
		enable, cs []byte
	}{
		{1, "Accès IOS", 1, sceller(utilisateurSSH), sceller(mdpSSH), sceller(enableSSH), nil},
		{2, "Clé IOS", 1, sceller(utilisateurSSH), nil, nil, sceller(string(pem.EncodeToMemory(blocPEM)))},
		{3, "Autre site", 2, sceller(utilisateurSSH), sceller(mdpSSH), nil, nil},
		{4, "Mauvais mot de passe", 1, sceller(utilisateurSSH), sceller("pas-le-bon-Zt9"), nil, nil},
	} {
		if _, err := b.d.DB.Exec(`INSERT INTO identifiants (id, nom, portee, site_id, utilisateur, mdp, enable, cle_ssh, cree_par, cree_le, modifie_le)
			VALUES (?, ?, 'site', ?, ?, ?, ?, ?, 1, 0, 0)`, q.id, q.nom, q.site, q.user, q.mdp, q.enable, q.cs); err != nil {
			t.Fatal(err)
		}
	}
	brancherSSHD(t, b, s, nil)
	return b, s
}

// serveur rend un serveur de test du hub pour u, en français.
func serveur(t *testing.T, b *banc, u *app.Utilisateur) *httptest.Server {
	t.Helper()
	h := b.hub(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, apptest.EnLangue(r, "fr")) }))
	t.Cleanup(srv.Close)
	return srv
}

// navSSH est un navigateur sur /ws/terminal : il lit tout ce qui arrive
// et garde la sortie complète et les messages.
type navSSH struct {
	t  *testing.T
	ws *websocket.Conn

	mu     sync.Mutex
	sortie bytes.Buffer
	textes []etatJSON
	bruts  []string
	ferme  bool
	change chan struct{}
}

func ouvrirNavSSH(t *testing.T, srv *httptest.Server, chemin string) *navSSH {
	t.Helper()
	n := &navSSH{t: t, ws: navigateur(t, srv, chemin), change: make(chan struct{}, 1)}
	go func() {
		for {
			typ, b, err := n.ws.Read(context.Background())
			n.mu.Lock()
			if err != nil {
				n.ferme = true
			} else if typ == websocket.MessageBinary {
				n.sortie.Write(b)
			} else {
				var m etatJSON
				json.Unmarshal(b, &m)
				n.textes = append(n.textes, m)
				n.bruts = append(n.bruts, string(b))
			}
			n.mu.Unlock()
			select {
			case n.change <- struct{}{}:
			default:
			}
			if err != nil {
				return
			}
		}
	}()
	return n
}

// attendre attend que cond soit vrai sur la sortie et les messages reçus.
func (n *navSSH) attendre(quoi string, cond func(sortie string, msgs []etatJSON) bool) {
	n.t.Helper()
	delai := time.After(echeance(n.t))
	for {
		n.mu.Lock()
		ok := cond(n.sortie.String(), n.textes)
		n.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-n.change:
		case <-delai:
			n.mu.Lock()
			defer n.mu.Unlock()
			n.t.Fatalf("%s : sortie %q, messages %v", quoi, n.sortie.String(), n.bruts)
		}
	}
}

func (n *navSSH) voit(s string) {
	n.t.Helper()
	n.attendre("sortie "+s, func(sortie string, _ []etatJSON) bool { return strings.Contains(sortie, s) })
}

// fin attend {"t":"fin"} et rend sa raison.
func (n *navSSH) fin() string {
	n.t.Helper()
	var raison string
	n.attendre("fin", func(_ string, msgs []etatJSON) bool {
		for _, m := range msgs {
			if m.T == "fin" {
				raison = m.Raison
				return true
			}
		}
		return false
	})
	return raison
}

func (n *navSSH) taper(s string) {
	n.t.Helper()
	if err := n.ws.Write(context.Background(), websocket.MessageBinary, []byte(s)); err != nil {
		n.t.Fatal(err)
	}
}

func (n *navSSH) commande(s string) {
	n.t.Helper()
	if err := n.ws.Write(context.Background(), websocket.MessageText, []byte(s)); err != nil {
		n.t.Fatal(err)
	}
}

// tout rend tout ce que le navigateur a reçu.
func (n *navSSH) tout() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sortie.String() + strings.Join(n.bruts, "\n")
}

// journalHub capture les journaux du hub (log) pendant le test.
func journalHub(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b syncBuffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(io.Discard) })
	return &b.Buffer
}

type syncBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

// aucunSecret vérifie qu'aucun secret ne figure dans l'enregistrement, le
// journal, la sortie du navigateur ni les journaux du hub.
func aucunSecret(t *testing.T, b *banc, nav *navSSH, journaux *bytes.Buffer) {
	t.Helper()
	var enr strings.Builder
	rows, err := b.d.DB.Query(`SELECT chemin FROM sessions_terminal`)
	if err != nil {
		t.Fatal(err)
	}
	var chemins []string
	for rows.Next() {
		var c string
		rows.Scan(&c)
		chemins = append(chemins, c)
	}
	rows.Close()
	for _, c := range chemins {
		enr.WriteString(strings.Join(lireCast(t, b, c), "\n"))
	}
	var journal strings.Builder
	rows, _ = b.d.DB.Query(`SELECT action || ' ' || IFNULL(detail, '') FROM journal`)
	for rows.Next() {
		var l string
		rows.Scan(&l)
		journal.WriteString(l + "\n")
	}
	rows.Close()
	for _, secret := range []string{mdpSSH, enableSSH, "pas-le-bon-Zt9", "PRIVATE KEY"} {
		for quoi, texte := range map[string]string{"enregistrement": enr.String(), "journal": journal.String(), "navigateur": nav.tout(), "journaux": journaux.String()} {
			if strings.Contains(texte, secret) {
				t.Errorf("%q dans %s", secret, quoi)
			}
		}
	}
}

// lireCast déchiffre l'enregistrement de chemin.
func lireCast(t *testing.T, b *banc, chemin string) []string {
	t.Helper()
	var id int64
	b.d.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE chemin = ?`, chemin).Scan(&id)
	return lireEnregistrementID(t, b, id)
}

// fermeturesPropres attend qu'aucune session ne reste ouverte : ni chez
// l'équipement, ni enregistrement, ni flux SSH du hub.
func fermeturesPropres(t *testing.T, b *banc, s *fauxSSHD) {
	t.Helper()
	attendreQue(t, func() bool {
		_, _, _, _, _, actives := s.etat()
		var ouvertes int
		b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE fin IS NULL`).Scan(&ouvertes)
		return actives == 0 && ouvertes == 0 && fluxSSHActifs() == 0
	})
}

const cheminSSH = "/ws/terminal?device=1&type=ssh&address=192.0.2.10&cols=100&rows=30"

// TestSSHIdentifiantDuCoffre : un identifiant du site ouvre la session à
// travers un flux tcp du boîtier vers l'adresse déclarée ; frappes,
// redimensionnement, enregistrement de type ssh, journal (qui, adresse,
// nom de l'identifiant, début, fin), aucun secret ailleurs que chez
// l'équipement.
func TestSSHIdentifiantDuCoffre(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n.voit("rtr-wan-01#")
	if c := b.demandesTCP(); len(c) != 1 || c[0] != "192.0.2.10:22" {
		t.Fatalf("flux demandés : %v", c)
	}
	n.taper("show clock\r")
	n.voit("show clock")
	n.taper("enable\r")
	n.voit("Password: ")
	n.taper(enableSSH + "\r")
	n.commande(`{"t":"taille","cols":132,"lignes":40}`)
	attendreQue(t, func() bool {
		_, _, _, tailles, recu, _ := s.etat()
		return strings.Contains(recu, enableSSH) && slices.Contains(tailles, [2]int{132, 40})
	})
	mdps, cles, pty, _, _, _ := s.etat()
	if !slices.Equal(mdps, []string{mdpSSH}) || cles != 0 || pty != [2]int{100, 30} {
		t.Fatalf("mots de passe %d, clés %d, pty %v", len(mdps), cles, pty)
	}
	n.taper("exit\r")
	if r := n.fin(); r != "Session SSH terminée" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
	var typ, port, titre string
	b.d.DB.QueryRow(`SELECT type, port_id, titre FROM sessions_terminal`).Scan(&typ, &port, &titre)
	if typ != "ssh" || port != "ssh:192.0.2.10" || titre != "Relais-01 · rtr-wan-01" && titre != "Relais-01 · 192.0.2.10" {
		t.Fatalf("session %q %q %q", typ, port, titre)
	}
	lignes := lireEnregistrementID(t, b, 1)
	if !strings.Contains(strings.Join(lignes, "\n"), "rtr-wan-01#") || !strings.Contains(strings.Join(lignes, "\n"), `"r","132x40"`) {
		t.Fatalf("enregistrement %v", lignes)
	}
	attendus := map[string]string{
		"journal.credential_used":            "Accès IOS",
		"console.audit.ssh_opened":           "192.0.2.10:22 · Accès IOS",
		"console.audit.ssh_closed":           "192.0.2.10:22",
		"console.audit.ssh_host_key_trusted": "192.0.2.10:22 · SHA256:",
	}
	for action, detail := range attendus {
		var acteur, d string
		var boitier int64
		if err := b.d.DB.QueryRow(`SELECT acteur, boitier_id, IFNULL(detail, '') FROM journal WHERE action = ?`, action).Scan(&acteur, &boitier, &d); err != nil {
			t.Errorf("%s : %v", action, err)
			continue
		}
		if acteur != "Léa" || boitier != 1 || !strings.Contains(d, detail) {
			t.Errorf("%s : %q %d %q", action, acteur, boitier, d)
		}
	}
	// Le secret n'est descellé qu'après la clé d'hôte vérifiée.
	var cle, usage int64
	b.d.DB.QueryRow(`SELECT id FROM journal WHERE action = 'console.audit.ssh_host_key_trusted'`).Scan(&cle)
	b.d.DB.QueryRow(`SELECT id FROM journal WHERE action = 'journal.credential_used'`).Scan(&usage)
	if cle == 0 || usage < cle {
		t.Errorf("identifiant journalisé (%d) avant la clé d'hôte retenue (%d)", usage, cle)
	}
	aucunSecret(t, b, n, journaux)
}

// TestSSHCleDuCoffre : un identifiant à clé privée s'authentifie par clé,
// sans mot de passe.
func TestSSHCleDuCoffre(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=2")
	n.voit("rtr-wan-01#")
	if mdps, cles, _, _, _, _ := s.etat(); len(mdps) != 0 || cles == 0 {
		t.Fatalf("mots de passe %d, clés %d", len(mdps), cles)
	}
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	aucunSecret(t, b, n, journaux)
}

// TestSSHCleDuCoffreIllisible : une clé privée du coffre illisible
// arrête la session au moment de s'authentifier, sans rien envoyer et sans
// citer la clé.
func TestSSHCleDuCoffreIllisible(t *testing.T) {
	b, s := bancSSH(t)
	c, err := b.d.Cles.Sceller([]byte("pas une clé"))
	if err != nil {
		t.Fatal(err)
	}
	b.d.DB.Exec(`UPDATE identifiants SET cle_ssh = ? WHERE id = 2`, c)
	n := ouvrirNavSSH(t, serveur(t, b, lea), cheminSSH+"&credential=2")
	if r := n.fin(); r != "Clé SSH de l'identifiant illisible" {
		t.Fatalf("raison %q", r)
	}
	if mdps, cles, _, _, _, _ := s.etat(); len(mdps) != 0 || cles != 0 {
		t.Fatalf("mots de passe %d, clés %d", len(mdps), cles)
	}
	fermeturesPropres(t, b, s)
}

// TestSSHSaisieALaMain : sans identifiant, le hub demande l'utilisateur
// (avec écho) puis, après la clé d'hôte, le mot de passe (sans écho) ; un
// refus laisse réessayer. Rien de saisi n'est gardé.
func TestSSHSaisieALaMain(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH)
	n.voit("Utilisateur : ")
	if len(b.demandesTCP()) != 0 {
		t.Fatal("flux ouvert avant l'utilisateur")
	}
	n.taper(utilisateurSSH + "\r")
	n.voit("Mot de passe : ")
	n.taper("pas-le-bon-Zt9\r")
	n.voit("Accès refusé")
	n.taper(mdpSSH + "\r")
	n.voit("rtr-wan-01#")
	if !strings.Contains(n.tout(), "Utilisateur : "+utilisateurSSH) {
		t.Error("utilisateur sans écho")
	}
	if mdps, _, _, _, _, _ := s.etat(); !slices.Equal(mdps, []string{"pas-le-bon-Zt9", mdpSSH}) {
		t.Fatalf("mots de passe reçus : %d", len(mdps))
	}
	if d := texteJournal(t, b, "console.audit.ssh_opened"); !strings.Contains(d, "192.0.2.10:22 · Saisie à la main") {
		t.Fatalf("journal %q", d)
	}
	if n := compter(t, b, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`); n != 0 {
		t.Fatalf("identifiant du coffre journalisé : %d", n)
	}
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	aucunSecret(t, b, n, journaux)
}

// TestSSHSaisieAnnulee : Ctrl+C à l'invite du hub ferme proprement, sans
// rien ouvrir vers l'équipement.
func TestSSHSaisieAnnulee(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH)
	n.voit("Utilisateur : ")
	n.taper("adm\x03")
	if r := n.fin(); r != "Saisie annulée" {
		t.Fatalf("raison %q", r)
	}
	if len(b.demandesTCP()) != 0 {
		t.Fatal("flux ouvert")
	}
	fermeturesPropres(t, b, s)
}

// TestSSHPremiereCleRetenue : la clé présentée à la première connexion
// est retenue (journalisée par son empreinte) ; la suivante passe.
func TestSSHPremiereCleRetenue(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	for range 2 {
		n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
		n.voit("rtr-wan-01#")
		n.ws.Close(websocket.StatusNormalClosure, "")
		fermeturesPropres(t, b, s)
	}
	a, err := connexions.AdresseDeclaree(context.Background(), b.d, 1, "ssh:192.0.2.10")
	if err != nil || a.CleHote != texteCle(s.cle.PublicKey()) || a.CleVue != "" {
		t.Fatalf("%+v %v", a, err)
	}
	if n := compter(t, b, `SELECT COUNT(*) FROM journal WHERE action = 'console.audit.ssh_host_key_trusted'`); n != 1 {
		t.Fatalf("%d clés retenues", n)
	}
}

// TestSSHCleChangeeRefusee : une clé d'hôte différente de la clé retenue
// bloque la connexion avant toute authentification ; elle est notée pour
// l'admin, la page le dit, et rien ne s'ouvre plus tant qu'elle n'est pas
// acceptée.
func TestSSHCleChangeeRefusee(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	ancienne := texteCle(signataire(t).PublicKey())
	b.d.DB.Exec(`UPDATE connexions_declarees SET cle_hote = ? WHERE adresse = '192.0.2.10'`, ancienne)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); r != "Clé d'hôte de 192.0.2.10 changée : connexion refusée" {
		t.Fatalf("raison %q", r)
	}
	if mdps, cles, _, _, _, _ := s.etat(); len(mdps) != 0 || cles != 0 {
		t.Fatal("authentification tentée malgré la clé changée")
	}
	// Le secret n'est pas descellé : aucun usage du coffre au journal.
	if n := compter(t, b, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`); n != 0 {
		t.Fatalf("identifiant du coffre journalisé malgré la clé changée : %d", n)
	}
	fermeturesPropres(t, b, s)
	a, _ := connexions.AdresseDeclaree(context.Background(), b.d, 1, "ssh:192.0.2.10")
	if a.CleHote != ancienne || a.CleVue != texteCle(s.cle.PublicKey()) {
		t.Fatalf("%+v", a)
	}
	if d := texteJournal(t, b, "console.audit.ssh_host_key_changed"); !strings.Contains(d, connexions.Empreinte(ancienne)) || !strings.Contains(d, connexions.Empreinte(a.CleVue)) {
		t.Fatalf("journal %q", d)
	}
	// La page dit l'alerte, sans terminal ; seul l'admin a le bouton.
	_, corps := b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10")
	if strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Clé d&#39;hôte changée") || strings.Contains(corps, "/hostkey") {
		t.Fatal("page technicienne")
	}
	admin := &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin", TousSites: true}
	b.d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0)`)
	w := httptest.NewRecorder()
	b.hub(admin).ServeHTTP(w, apptest.EnLangue(httptest.NewRequest("GET", "/devices/1/terminal?c=ssh%3A192.0.2.10", nil), "fr"))
	// html/template écrit « + » &#43; ; le navigateur le relit « + ».
	corps = strings.ReplaceAll(w.Body.String(), "&#43;", "+")
	courte := func(e string) string { return e[:18] + "…" + e[len(e)-5:] }
	for _, m := range []string{`action="/devices/1/connections/ssh:192.0.2.10/hostkey"`, `data-elevation`, `name="empreinte" value="` + connexions.Empreinte(a.CleVue) + `"`,
		`title="` + connexions.Empreinte(ancienne) + `"`, `>` + courte(connexions.Empreinte(ancienne)) + `</button>`, `>` + courte(connexions.Empreinte(a.CleVue)) + `</button>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page admin : manque %q", m)
		}
	}
	// Deuxième tentative : refusée sans rien ouvrir.
	avant := len(b.demandesTCP())
	n = ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); !strings.Contains(r, "changée") {
		t.Fatalf("raison %q", r)
	}
	if len(b.demandesTCP()) != avant {
		t.Fatal("flux ouvert malgré la clé changée")
	}
}

// TestSSHAdresseNonDeclareeRefusee : adresse non déclarée ou retirée,
// boîtier d'un autre site, boîtier sans site pour un technicien,
// identifiant d'un autre site : refus, rien n'est ouvert.
func TestSSHAdresseNonDeclareeRefusee(t *testing.T) {
	b, _ := bancSSH(t)
	b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le, retiree_le) VALUES (1, 'ssh', '192.0.2.20', 22, 0, 1)`)
	b.d.DB.Exec(`INSERT INTO boitiers (id, nom, version_agent) VALUES (2, 'Relais-02', '0.7.0')`)
	b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (2, 'ssh', '192.0.2.30', 22, 0)`)
	b.d.Agents.(*apptest.FauxAgents).Connecter(2)
	autreSite := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	duSite := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	for _, c := range []struct {
		u    *app.Utilisateur
		url  string
		code int
	}{
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.99", http.StatusNotFound},
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.20", http.StatusNotFound},
		{lea, "/ws/terminal?device=1&type=ssh&address=sw-acces-01", http.StatusBadRequest},
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.10&port=console1", http.StatusBadRequest},
		{lea, "/ws/terminal?device=1&type=ssh", http.StatusBadRequest},
		{lea, "/ws/terminal?device=1&port=console1&address=192.0.2.10", http.StatusBadRequest},
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.10&credential=x", http.StatusBadRequest},
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.10&credential=3", http.StatusNotFound},
		{lea, "/ws/terminal?device=1&type=ssh&address=192.0.2.10&credential=99", http.StatusNotFound},
		{autreSite, "/ws/terminal?device=1&type=ssh&address=192.0.2.10", http.StatusNotFound},
		{duSite, "/ws/terminal?device=2&type=ssh&address=192.0.2.30", http.StatusNotFound}, // sans site : admin seulement (I2)
	} {
		w := httptest.NewRecorder()
		b.hub(c.u).ServeHTTP(w, httptest.NewRequest("GET", c.url, nil))
		if w.Code != c.code {
			t.Errorf("%s %s : %d, %d attendu", c.u.Nom, c.url, w.Code, c.code)
		}
	}
	if b.ouvert != 0 || compter(t, b, `SELECT COUNT(*) FROM sessions_terminal`) != 0 || compter(t, b, `SELECT COUNT(*) FROM journal`) != 0 {
		t.Fatal("quelque chose a été ouvert")
	}
	// Page : un technicien d'un autre site ne voit pas le boîtier ; sans
	// site, il voit l'adresse sans terminal.
	w := httptest.NewRecorder()
	b.hub(autreSite).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal?c=ssh%3A192.0.2.10", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("page autre site : %d", w.Code)
	}
	w = httptest.NewRecorder()
	b.hub(duSite).ServeHTTP(w, apptest.EnLangue(httptest.NewRequest("GET", "/devices/2/terminal?c=ssh%3A192.0.2.30", nil), "fr"))
	if corps := w.Body.String(); w.Code != http.StatusOK || strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Réservé aux techniciens du site") {
		t.Errorf("page sans site : %d", w.Code)
	}
}

// TestSSHAgentAncien : un agent 0.6.1 garde l'adresse au sélecteur avec
// le badge ; le flux se ferme sur ce motif sans rien demander au boîtier
// ni ouvrir de secret.
func TestSSHAgentAncien(t *testing.T) {
	b, _ := bancSSH(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.1' WHERE id = 1`)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); r != "Agent à mettre à jour" {
		t.Fatalf("raison %q", r)
	}
	if b.ouvert != 0 || compter(t, b, `SELECT COUNT(*) FROM journal`) != 0 || compter(t, b, `SELECT COUNT(*) FROM sessions_terminal`) != 0 {
		t.Fatal("tentative vers un agent 0.6.1")
	}
}

// TestSSHNomLu : le nom lu sur l'invite de l'équipement nomme l'adresse,
// sans écraser un nom choisi.
func TestSSHNomLu(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n.voit("rtr-wan-01#")
	attendreQue(t, func() bool {
		var nom string
		b.d.DB.QueryRow(`SELECT IFNULL(nom_lu, '') FROM connexions_declarees WHERE adresse = '192.0.2.10'`).Scan(&nom)
		return nom == "rtr-wan-01"
	})
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
}

// TestSSHMotDePasseJamaisEnregistre : ni le mot de passe du coffre, ni
// celui tapé à l'invite du hub, ni celui tapé à l'invite de l'équipement
// (qui ne l'affiche pas) ne figurent dans l'enregistrement, le journal ou
// les journaux du hub ; un refus d'authentification non plus.
func TestSSHMotDePasseJamaisEnregistre(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=4")
	if r := n.fin(); r != "Authentification refusée par 192.0.2.10" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
	aucunSecret(t, b, n, journaux)
	n = ouvrirNavSSH(t, srv, cheminSSH)
	n.voit("Utilisateur : ")
	n.taper(utilisateurSSH + "\r")
	n.voit("Mot de passe : ")
	n.taper(mdpSSH + "\r")
	n.voit("rtr-wan-01#")
	n.taper("enable\r")
	n.voit("Password: ")
	n.taper(enableSSH + "\r")
	attendreQue(t, func() bool { _, _, _, _, recu, _ := s.etat(); return strings.Contains(recu, enableSSH) })
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	aucunSecret(t, b, n, journaux)
}

// TestSSHAlgorithmesAnciens : un équipement qui n'offre que les
// algorithmes d'un vieil IOS (diffie-hellman-group14-sha1, ssh-rsa,
// aes128-cbc) est joint, et c'est journalisé ; un équipement moderne
// négocie des algorithmes sûrs, sans rien d'ancien.
func TestSSHAlgorithmesAnciens(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n.voit("rtr-wan-01#")
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	s.mu.Lock()
	moderne := s.algos
	s.mu.Unlock()
	if moderne.KeyExchange == ssh.InsecureKeyExchangeDH14SHA1 || strings.HasSuffix(moderne.Read.Cipher, "-cbc") || moderne.HostKey == ssh.KeyAlgoRSA {
		t.Fatalf("moderne : %+v", moderne)
	}
	if compter(t, b, `SELECT COUNT(*) FROM journal WHERE action = 'console.audit.ssh_legacy'`) != 0 {
		t.Fatal("ancien journalisé à tort")
	}

	cleRSA, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s.cle, _ = ssh.NewSignerFromKey(cleRSA)
	s.cle, _ = ssh.NewSignerWithAlgorithms(s.cle.(ssh.AlgorithmSigner), []string{ssh.KeyAlgoRSA})
	s.config = func(c *ssh.ServerConfig) {
		c.KeyExchanges = []string{ssh.InsecureKeyExchangeDH14SHA1}
		c.Ciphers = []string{ssh.InsecureCipherAES128CBC}
		c.MACs = []string{ssh.HMACSHA1}
	}
	b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'ssh', '192.0.2.11', 22, 0)`)
	n = ouvrirNavSSH(t, srv, "/ws/terminal?device=1&type=ssh&address=192.0.2.11&credential=1")
	n.voit("rtr-wan-01#")
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	s.mu.Lock()
	ancien := s.algos
	s.mu.Unlock()
	if ancien.KeyExchange != ssh.InsecureKeyExchangeDH14SHA1 || ancien.Read.Cipher != ssh.InsecureCipherAES128CBC || ancien.HostKey != ssh.KeyAlgoRSA {
		t.Fatalf("ancien : %+v", ancien)
	}
	d := texteJournal(t, b, "console.audit.ssh_legacy")
	for _, m := range []string{"192.0.2.11:22", ssh.InsecureKeyExchangeDH14SHA1, ssh.InsecureCipherAES128CBC, ssh.KeyAlgoRSA} {
		if !strings.Contains(d, m) {
			t.Errorf("journal %q : manque %q", d, m)
		}
	}
}

// TestSSHAlgorithmesBornes : seuls les anciens algorithmes nommés sont
// ajoutés, après les algorithmes sûrs ; rien de plus ancien (group1,
// 3des, arcfour).
func TestSSHAlgorithmesBornes(t *testing.T) {
	a := algorithmesSSH()
	sur := ssh.SupportedAlgorithms()
	for nom, c := range map[string]struct{ l, sur, anciens []string }{
		"kex":     {a.KeyExchanges, sur.KeyExchanges, []string{ssh.InsecureKeyExchangeDH14SHA1}},
		"ciphers": {a.Ciphers, sur.Ciphers, []string{ssh.InsecureCipherAES128CBC}},
		"macs":    {a.MACs, sur.MACs, nil},
		"hôte":    {a.HostKeys, sur.HostKeys, []string{ssh.KeyAlgoRSA}},
	} {
		if !slices.Equal(c.l, append(slices.Clone(c.sur), c.anciens...)) {
			t.Errorf("%s : %v", nom, c.l)
		}
	}
}

// TestSSHInjoignable : un équipement injoignable (refus de l'agent) ferme
// la session avec un message sobre, sans session orpheline.
func TestSSHInjoignable(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	brancherSSHD(t, b, s, errors.New("passerelle: flux refusé : connexion refusée"))
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); r != "Équipement injoignable : 192.0.2.10" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
	aucunSecret(t, b, n, journaux)
}

// TestSSHCoupureAgent : la coupure du lien avec le boîtier en pleine
// session la ferme proprement, chez le hub comme chez l'équipement.
func TestSSHCoupureAgent(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	var tcp *fluxTCPFaux
	fa := b.d.Agents.(*apptest.FauxAgents)
	precedent := fa.Flux
	fa.Flux = func(id int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		f, err := precedent(id, o)
		if x, ok := f.(*fluxTCPFaux); ok {
			b.mu.Lock()
			tcp = x
			b.mu.Unlock()
		}
		return f, err
	}
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n.voit("rtr-wan-01#")
	b.mu.Lock()
	tcp.mu.Lock()
	tcp.raison = "boîtier déconnecté"
	tcp.mu.Unlock()
	b.mu.Unlock()
	s.couper()
	if r := n.fin(); r != "Connexion SSH perdue" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
}

// TestSSHDelaiPoignee : un équipement qui ne répond pas ferme la session
// au bout du délai.
func TestSSHDelaiPoignee(t *testing.T) {
	b, s := bancSSH(t)
	s.muet = true
	avant := delaiPoignee
	delaiPoignee = 200 * time.Millisecond
	t.Cleanup(func() { delaiPoignee = avant })
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); r != "Délai dépassé : 192.0.2.10 ne répond pas" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
}

// TestSSHFermetureEnCours : quitter pendant la saisie ou la poignée de
// main ne laisse ni goroutine ni session.
func TestSSHFermetureEnCours(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH)
	n.voit("Utilisateur : ")
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	s.muet = true
	n = ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n.voit("192.0.2.10")
	attendreQue(t, func() bool { return len(b.demandesTCP()) == 1 })
	n.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
}

// TestSSHPrive : chaque ouverture a sa session, jamais partagée avec un
// autre navigateur.
func TestSSHPrive(t *testing.T) {
	b, s := bancSSH(t)
	srv := serveur(t, b, lea)
	srvMarc := serveur(t, b, marc)
	n1 := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	n1.voit("rtr-wan-01#")
	n2 := ouvrirNavSSH(t, srvMarc, cheminSSH)
	n2.voit("Utilisateur : ")
	if strings.Contains(n2.tout(), "rtr-wan-01#") {
		t.Fatal("session partagée")
	}
	n1.ws.Close(websocket.StatusNormalClosure, "")
	n2.ws.Close(websocket.StatusNormalClosure, "")
	fermeturesPropres(t, b, s)
	if n := compter(t, b, `SELECT COUNT(*) FROM sessions_terminal WHERE type = 'ssh'`); n != 2 {
		t.Fatalf("%d sessions", n)
	}
}

// TestSSHPage : avec un agent 0.7.0, l'onglet porte le terminal de
// l'adresse, le choix de l'identifiant (ceux du site, saisie à la main) et
// le bouton de connexion ; jamais un secret. La session est privée : ni
// « Rendre la main » ni Break.
func TestSSHPage(t *testing.T) {
	b, _ := bancSSH(t)
	code, corps := b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10")
	if code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	for _, m := range []string{`data-terminal`, `data-ssh="192.0.2.10"`, `data-boitier="1"`, `data-identifiant`, `<option value="">Saisie à la main</option>`,
		`<option value="1" selected>Accès IOS</option>`, `<option value="2">Clé IOS</option>`, `data-action="ouvrir"`, "Se connecter", "/static/js/terminal.js"} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	for _, x := range []string{"Autre site", mdpSSH, utilisateurSSH + "<", "PRIVATE", `data-port=`, `data-action="rendre"`, `data-action="break"`} {
		if strings.Contains(corps, x) {
			t.Errorf("%q ressort", x)
		}
	}
}

func texteJournal(t *testing.T, b *banc, action string) string {
	t.Helper()
	var d string
	if err := b.d.DB.QueryRow(`SELECT IFNULL(detail, '') FROM journal WHERE action = ? ORDER BY id DESC LIMIT 1`, action).Scan(&d); err != nil {
		t.Fatalf("%s : %v", action, err)
	}
	return d
}

func compter(t *testing.T, b *banc, q string) int {
	t.Helper()
	var n int
	if err := b.d.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// lireEnregistrementID déchiffre l'enregistrement de la session id.
func lireEnregistrementID(t *testing.T, b *banc, id int64) []string {
	t.Helper()
	var chemin string
	if err := b.d.DB.QueryRow(`SELECT chemin FROM sessions_terminal WHERE id = ?`, id).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(b.d.Cfg.Donnees, chemin))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := b.d.Cles.Lecteur(f)
	if err != nil {
		t.Fatal(err)
	}
	brut, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(brut), "\n")
}
