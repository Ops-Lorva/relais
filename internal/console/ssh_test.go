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

// Test secrets: none must come out anywhere other than to the fake device
// (browser, recording, log, hub logs).
const (
	utilisateurSSH = "admin"
	mdpSSH         = "mdp-ios-Xq7"
	enableSSH      = "enable-secret-Kp3"
)

// fauxSSHD is an in-memory SSH device: user admin, password mdpSSH or
// authorised key; once the shell is open, it answers with its prompt at
// each carriage return, without echo after "enable" (like IOS at
// "Password:"), and "exit" closes the session.
type fauxSSHD struct {
	t      *testing.T
	invite string
	cle    ssh.Signer // host key
	config func(*ssh.ServerConfig)
	muet   bool // sends nothing: the handshake never completes
	// reponses: output of a command line, before the prompt (OpenCLI).
	reponses map[string]string

	mu         sync.Mutex
	autorisee  ssh.PublicKey
	mdps       []string // passwords received
	clesEssaye int
	pty        [2]int // columns, rows requested
	tailles    [][2]int
	recu       bytes.Buffer
	algos      ssh.NegotiatedAlgorithms
	conns      []net.Conn
	actives    int // connections in progress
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

// texteCle returns a public key in authorized_keys format, without a line
// ending, as the hub retains it.
func texteCle(p ssh.PublicKey) string { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(p))) }

// connecter returns the hub side of a connection served by the fake sshd,
// through a real local tcp connection (net.Pipe, unbuffered, would block
// the version exchange, written by both sides at once).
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

// couper cuts all the connections like an agent that disappears.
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
				if r, ok := s.reponses[l]; ok {
					io.WriteString(ch, "\r\n"+r)
				}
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

// fluxTCPFaux is the agent's tcp stream to the device; raison, if set, is
// returned as by the gateway (box disconnected).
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

// brancherSSHD: each tcp stream requested from the box leads to the fake
// sshd; the requests are kept in b.demandes. erreur, if non-nil, refuses
// the opening (device unreachable).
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

// demandesTCP returns the targets of the requested tcp streams.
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

// bancSSH: box 1 (agent 0.7.0, site 1) with 192.0.2.10 declared;
// credential "Accès IOS" of site 1 (user and password), "Clé IOS" (user
// and private key authorised by the fake sshd), "Autre site" of site 2.
// Returns the plugged-in fake sshd.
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

// serveur returns a hub test server for u, in French.
func serveur(t *testing.T, b *banc, u *app.Utilisateur) *httptest.Server {
	t.Helper()
	h := b.hub(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, apptest.EnLangue(r, "fr")) }))
	t.Cleanup(srv.Close)
	return srv
}

// navSSH is a browser on /ws/terminal: it reads everything that arrives
// and keeps the complete output and the messages.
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

// attendre waits for cond to be true on the output and messages received.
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

// fin waits for {"t":"fin"} and returns its reason.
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

// tout returns everything the browser received.
func (n *navSSH) tout() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sortie.String() + strings.Join(n.bruts, "\n")
}

// journalHub captures the hub's logs (log) during the test.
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

// aucunSecret checks that no secret appears in the recording, the log,
// the browser's output nor the hub's logs.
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

// lireCast decrypts the recording at chemin.
func lireCast(t *testing.T, b *banc, chemin string) []string {
	t.Helper()
	var id int64
	b.d.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE chemin = ?`, chemin).Scan(&id)
	return lireEnregistrementID(t, b, id)
}

// fermeturesPropres waits until no session stays open: neither at the
// device, nor recording, nor hub SSH stream.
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

// TestSSHIdentifiantDuCoffre: a credential of the site opens the session
// through a tcp stream of the box to the declared address; keystrokes,
// resizing, ssh-type recording, log (who, address, credential name,
// start, end), no secret anywhere other than at the device.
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
	// The secret is only unsealed after the host key is verified.
	var cle, usage int64
	b.d.DB.QueryRow(`SELECT id FROM journal WHERE action = 'console.audit.ssh_host_key_trusted'`).Scan(&cle)
	b.d.DB.QueryRow(`SELECT id FROM journal WHERE action = 'journal.credential_used'`).Scan(&usage)
	if cle == 0 || usage < cle {
		t.Errorf("identifiant journalisé (%d) avant la clé d'hôte retenue (%d)", usage, cle)
	}
	aucunSecret(t, b, n, journaux)
}

// TestSSHCleDuCoffre: a private-key credential authenticates by key,
// without a password.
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

// TestSSHCleDuCoffreIllisible: an unreadable vault private key stops the
// session when authenticating, without sending anything and without
// quoting the key.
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

// TestSSHSaisieALaMain: without a credential, the hub asks for the user
// (with echo) then, after the host key, the password (without echo); a
// refusal lets you retry. Nothing entered is kept.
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

// TestSSHSaisieAnnulee: Ctrl+C at the hub's prompt closes cleanly,
// without opening anything to the device.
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

// TestSSHPremiereCleRetenue: the key presented at the first connection is
// retained (logged by its fingerprint); the next one goes through.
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

// TestSSHCleChangeeRefusee: a host key different from the retained key
// blocks the connection before any authentication; it is recorded for the
// admin, the page says so, and nothing opens any more until it is
// accepted.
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
	// The secret is not unsealed: no vault use in the log.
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
	// The page shows the alert, without a terminal; only the admin has the
	// button.
	_, corps := b.page(t, "/devices/1/terminal?c=ssh%3A192.0.2.10")
	if strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Clé d&#39;hôte changée") || strings.Contains(corps, "/hostkey") {
		t.Fatal("page technicienne")
	}
	admin := &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin", TousSites: true}
	b.d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0)`)
	w := httptest.NewRecorder()
	b.hub(admin).ServeHTTP(w, apptest.EnLangue(httptest.NewRequest("GET", "/devices/1/terminal?c=ssh%3A192.0.2.10", nil), "fr"))
	// html/template writes "+" as &#43;; the browser reads it back as "+".
	corps = strings.ReplaceAll(w.Body.String(), "&#43;", "+")
	courte := func(e string) string { return e[:18] + "…" + e[len(e)-5:] }
	for _, m := range []string{`action="/devices/1/connections/ssh:192.0.2.10/hostkey"`, `data-elevation`, `name="empreinte" value="` + connexions.Empreinte(a.CleVue) + `"`,
		`title="` + connexions.Empreinte(ancienne) + `"`, `>` + courte(connexions.Empreinte(ancienne)) + `</button>`, `>` + courte(connexions.Empreinte(a.CleVue)) + `</button>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page admin : manque %q", m)
		}
	}
	// Second attempt: refused without opening anything.
	avant := len(b.demandesTCP())
	n = ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); !strings.Contains(r, "changée") {
		t.Fatalf("raison %q", r)
	}
	if len(b.demandesTCP()) != avant {
		t.Fatal("flux ouvert malgré la clé changée")
	}
}

// TestSSHAdresseNonDeclareeRefusee: undeclared or removed address, box of
// another site, box without a site for a technician, credential of
// another site: refusal, nothing is opened.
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
		{duSite, "/ws/terminal?device=2&type=ssh&address=192.0.2.30", http.StatusNotFound}, // no site: admin only (I2)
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
	// Page: a technician of another site does not see the box; without a
	// site, they see the address without a terminal.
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

// TestSSHAgentAncien: a 0.6.1 agent keeps the address in the selector
// with the badge; the stream closes on this reason without asking the box
// anything or opening a secret.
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

// TestSSHNomLu: the name read from the device's prompt names the address,
// without overwriting a chosen name.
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

// TestSSHMotDePasseJamaisEnregistre: neither the vault password, nor the
// one typed at the hub's prompt, nor the one typed at the device's prompt
// (which does not display it) appear in the recording, the log or the
// hub's logs; an authentication refusal neither.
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

// TestSSHAlgorithmesAnciens: a device that only offers the algorithms of
// an old IOS (diffie-hellman-group14-sha1, ssh-rsa, aes128-cbc) is
// reached, and it is logged; a modern device negotiates safe algorithms,
// with nothing old.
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

// TestSSHAlgorithmesBornes: only the named old algorithms are added,
// after the safe algorithms; nothing older (group1, 3des, arcfour).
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

// TestSSHInjoignable: an unreachable device (agent refusal) closes the
// session with a sober message, without an orphan session.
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

// TestSSHAdresseRefuseeParLeBoitier: a box that refuses the address (an
// agent before 1.7.0 and a public address) says that the agent needs an
// update, as the Web tab does.
func TestSSHAdresseRefuseeParLeBoitier(t *testing.T) {
	b, s := bancSSH(t)
	brancherSSHD(t, b, s, errors.New("passerelle: flux refusé : cible refusée"))
	srv := serveur(t, b, lea)
	n := ouvrirNavSSH(t, srv, cheminSSH+"&credential=1")
	if r := n.fin(); r != "Adresse refusée par le boîtier (ses propres adresses ; une adresse publique demande un agent à jour) : 192.0.2.10" {
		t.Fatalf("raison %q", r)
	}
	fermeturesPropres(t, b, s)
}

// TestSSHCoupureAgent: cutting the link with the box mid-session closes
// it cleanly, at the hub as at the device.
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

// TestSSHDelaiPoignee: a device that does not answer closes the session
// after the timeout.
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

// TestSSHFermetureEnCours: leaving during the input or the handshake
// leaves neither goroutine nor session.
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

// TestSSHPrive: each opening has its own session, never shared with
// another browser.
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

// TestSSHPage: with a 0.7.0 agent, the tab carries the address's
// terminal, the choice of credential (those of the site, manual entry)
// and the connect button; never a secret. The session is private: neither
// "Rendre la main" nor Break.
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

// lireEnregistrementID decrypts the recording of session id.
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
