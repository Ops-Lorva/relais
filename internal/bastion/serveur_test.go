package bastion

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// banniere is the first line of the box's fake sshd.
const banniere = "SSH-2.0-FauxSSHD"

// banc is a test hub: database with two sites, a box Relais-01 (site 1,
// online, tunnel IP 10.77.0.2), Léa (technician of site 1) and Marc
// (technician of site 2), each with their key; the SSH server listens on
// a local address. The streams opened on the box end at a fake sshd that
// sends its banner then echoes what it receives.
type banc struct {
	d       *app.Deps
	s       *Serveur
	adresse string
	lea     ssh.Signer
	marc    ssh.Signer

	arreter func() // stops the server and waits for Servir to end

	mu      sync.Mutex
	ouverts []agentproto.OuvrirFlux
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (1, 'Relais-01', 1, '10.77.0.2')`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, identifiant) VALUES
			(1, 'lea@example.test', 'Léa', 'technicien', 0, 'x', 0, 'lea'),
			(2, 'marc@example.test', 'Marc', 'technicien', 0, 'x', 0, 'marc')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{d: d, lea: cleTest(t), marc: cleTest(t)}
	b.ajouterCle(t, 1, b.lea)
	b.ajouterCle(t, 2, b.marc)
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Flux = func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		b.mu.Lock()
		b.ouverts = append(b.ouverts, o)
		b.mu.Unlock()
		hub, boitier := net.Pipe()
		go fauxSSHD(boitier)
		return fluxTest{hub}, nil
	}
	fa.Connecter(1)

	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	s, err := NouveauServeur(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	servi := make(chan struct{})
	go func() { defer close(servi); s.Servir(ctx, ln) }()
	attendreQue(t, func() bool { return s.Ecoute() != "" })
	b.arreter = func() {
		annuler()
		<-servi
	}
	// Servir returns before the database is closed.
	t.Cleanup(b.arreter)
	b.s, b.adresse = s, ln.Addr().String()
	return b
}

// fauxSSHD plays the role of the box's sshd.
func fauxSSHD(c net.Conn) {
	defer c.Close()
	if _, err := io.WriteString(c, banniere+"\r\n"); err != nil {
		return
	}
	io.Copy(c, c)
}

type fluxTest struct{ net.Conn }

func (fluxTest) Taille(cols, lignes int) error { return nil }
func (fluxTest) Break() error                  { return nil }

func cleTest(t *testing.T) ssh.Signer {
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

func (b *banc) ajouterCle(t *testing.T, utilisateurID int64, s ssh.Signer) {
	t.Helper()
	pub := s.PublicKey()
	if _, err := b.d.DB.Exec(`INSERT INTO cles_ssh (utilisateur_id, nom, type, cle, empreinte, ajoutee_le) VALUES (?, 'poste', 'ed25519', ?, ?, 0)`,
		utilisateurID, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), ssh.FingerprintSHA256(pub)); err != nil {
		t.Fatal(err)
	}
}

// connexionsDe returns the number of SSH connections the server records
// for account id.
func (b *banc) connexionsDe(id int64) int {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n := 0
	for _, c := range b.s.connexions {
		if c.utilisateurID == id {
			n++
		}
	}
	return n
}

// nombreOuverts returns the number of streams open on the box.
func (b *banc) nombreOuverts() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.ouverts)
}

// connecter opens an SSH connection to the hub with the given methods.
func (b *banc) connecter(utilisateur string, methodes ...ssh.AuthMethod) (*ssh.Client, error) {
	return ssh.Dial("tcp", b.adresse, &ssh.ClientConfig{
		User:            utilisateur,
		Auth:            methodes,
		HostKeyCallback: ssh.FixedHostKey(b.s.CleHote()),
		Timeout:         5 * time.Second,
	})
}

func (b *banc) client(t *testing.T, utilisateur string, cle ssh.Signer) *ssh.Client {
	t.Helper()
	c, err := b.connecter(utilisateur, ssh.PublicKeys(cle))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// lireBanniere reads the first line received through the jump.
func lireBanniere(t *testing.T, c net.Conn) string {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(echeance(t)))
	l, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("bannière : %v", err)
	}
	return strings.TrimSpace(l)
}

// echeance bounds a wait by the test binary's deadline.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return time.Minute
	}
	return time.Until(d) * 9 / 10
}

// attenteMax bounds attendreQue: a condition that does not come in that
// time will not come, the test fails then rather than at the binary's
// deadline.
const attenteMax = 30 * time.Second

func attendreQue(t *testing.T, ok func() bool) {
	t.Helper()
	fin := time.Now().Add(min(echeance(t), attenteMax))
	for !ok() {
		if time.Now().After(fin) {
			t.Fatal("condition jamais remplie")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRebondOK: Léa jumps to her box by her short identifier, her
// e-mail, the box's name in another case or its tunnel IP; the hub opens
// a tcp stream to the box's sshd and relays the bytes.
func TestRebondOK(t *testing.T) {
	b := nouveauBanc(t)
	for _, c := range []struct{ utilisateur, cible string }{
		{"lea", "relais-01:22"},
		{"LEA@example.test", "Relais-01:22"},
		{"lea", "10.77.0.2:22"},
	} {
		cl := b.client(t, c.utilisateur, b.lea)
		conn, err := cl.Dial("tcp", c.cible)
		if err != nil {
			t.Fatalf("%s → %s : %v", c.utilisateur, c.cible, err)
		}
		if l := lireBanniere(t, conn); l != banniere {
			t.Fatalf("bannière %q", l)
		}
		conn.Close()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ouverts) != 3 {
		t.Fatalf("%d flux ouverts", len(b.ouverts))
	}
	for _, o := range b.ouverts {
		if o.Type != agentproto.TypeTCP || o.Cible != agentproto.CibleSSH {
			t.Fatalf("flux %+v", o)
		}
	}
}

// TestSSHSeulementRebond: password and keyboard-interactive refused; with
// a key, neither session, nor exec, nor tcpip-forward, nor direct-tcpip
// to a target other than port 22 of a box.
func TestSSHSeulementRebond(t *testing.T) {
	b := nouveauBanc(t)
	if c, err := b.connecter("lea", ssh.Password("x")); err == nil {
		c.Close()
		t.Fatal("mot de passe accepté")
	}
	if c, err := b.connecter("lea", ssh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) {
		return []string{"x"}, nil
	})); err == nil {
		c.Close()
		t.Fatal("clavier interactif accepté")
	}
	cl := b.client(t, "lea", b.lea)
	if s, err := cl.NewSession(); err == nil {
		err = s.Run("id")
		s.Close()
		t.Fatalf("session ouverte (exec : %v)", err)
	}
	if ln, err := cl.Listen("tcp", "127.0.0.1:0"); err == nil {
		ln.Close()
		t.Fatal("tcpip-forward accepté")
	}
	for _, cible := range []string{"relais-01:80", "127.0.0.1:22", "localhost:22", "inconnu:22", "10.77.0.3:22"} {
		if conn, err := cl.Dial("tcp", cible); err == nil {
			conn.Close()
			t.Fatalf("direct-tcpip vers %s accepté", cible)
		}
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
}

// TestRebondAutreSite: Marc, without a right on the box's site, connects
// to the hub but gets no stream to the box.
func TestRebondAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	cl := b.client(t, "marc", b.marc)
	if conn, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		conn.Close()
		t.Fatal("rebond accepté hors de ses sites")
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
	// The box moves to Marc's site: the next jump goes through, without
	// reconnecting (rights reread at channel opening).
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	conn, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

// TestRebondSansSite: a box without a site is only reachable by admins;
// Léa, technician, loses the jump (I2).
func TestRebondSansSite(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	cl := b.client(t, "lea", b.lea)
	if conn, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		conn.Close()
		t.Fatal("rebond d'un technicien vers un boîtier sans site")
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET role = 'admin' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	conn, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatalf("admin : %v", err)
	}
	conn.Close()
}

func TestRebondBoitierHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	b.d.Agents.(*apptest.FauxAgents).Deconnecter(1)
	cl := b.client(t, "lea", b.lea)
	_, err := cl.Dial("tcp", "relais-01:22")
	if err == nil {
		t.Fatal("rebond vers un boîtier hors ligne")
	}
	if !strings.Contains(err.Error(), "hors ligne") {
		t.Fatalf("raison : %v", err)
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
}

// TestRebondAgentTropAncien: a 0.3.1 agent does not serve the tcp stream;
// the jump is refused outright with the right reason, without requesting
// a stream.
func TestRebondAgentTropAncien(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 1`)
	cl := b.client(t, "lea", b.lea)
	_, err := cl.Dial("tcp", "relais-01:22")
	if err == nil {
		t.Fatal("rebond vers un agent 0.3.1")
	}
	if !strings.Contains(err.Error(), "0.4.0") {
		t.Fatalf("raison : %v", err)
	}
	if n := b.nombreOuverts(); n != 0 {
		t.Fatalf("%d flux ouverts", n)
	}
}

// TestRebondBoitierRevoque: a revoked box is no longer a target.
func TestRebondBoitierRevoque(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	cl := b.client(t, "lea", b.lea)
	if conn, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		conn.Close()
		t.Fatal("rebond vers un boîtier révoqué")
	}
}

// TestDixRebondsAuPlus: a user's eleventh simultaneous jump is refused;
// it goes through again as soon as a jump closes.
func TestDixRebondsAuPlus(t *testing.T) {
	b := nouveauBanc(t)
	cl := b.client(t, "lea", b.lea)
	var conns []net.Conn
	for i := 0; i < maxRebonds; i++ {
		c, err := cl.Dial("tcp", "relais-01:22")
		if err != nil {
			t.Fatalf("rebond %d : %v", i+1, err)
		}
		lireBanniere(t, c)
		conns = append(conns, c)
	}
	if c, err := cl.Dial("tcp", "relais-01:22"); err == nil {
		c.Close()
		t.Fatal("onzième rebond accepté")
	}
	conns[0].Close()
	attendreQue(t, func() bool { return b.s.nombre(1) < maxRebonds })
	c, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	for _, c := range conns[1:] {
		c.Close()
	}
}

// TestFermerUtilisateur: the Serveur closes the user's jumps to the boxes
// that garder refuses, and only those.
func TestFermerUtilisateur(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET tous_sites = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	cLea, err := b.client(t, "lea", b.lea).Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	lireBanniere(t, cLea)
	cMarc, err := b.client(t, "marc", b.marc).Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	lireBanniere(t, cMarc)

	if n := b.s.FermerUtilisateur(1, func(int64) bool { return true }); n != 0 {
		t.Fatalf("garder vrai : %d fermés", n)
	}
	if n := b.s.FermerUtilisateur(1, func(id int64) bool { return id != 1 }); n != 1 {
		t.Fatalf("%d fermés", n)
	}
	cLea.SetReadDeadline(time.Now().Add(echeance(t)))
	if _, err := io.ReadAll(cLea); err != nil {
		t.Fatalf("rebond de Léa : %v", err)
	}
	// Marc's stays open.
	if _, err := cMarc.Write([]byte("encore\n")); err != nil {
		t.Fatal(err)
	}
	cMarc.SetReadDeadline(time.Now().Add(echeance(t)))
	if l, err := bufio.NewReader(cMarc).ReadString('\n'); err != nil || l != "encore\n" {
		t.Fatalf("rebond de Marc : %q %v", l, err)
	}
	attendreQue(t, func() bool {
		var raison string
		b.d.DB.QueryRow(`SELECT IFNULL(raison_fin, '') FROM rebonds_ssh WHERE utilisateur_id = 1`).Scan(&raison)
		return raison == raisonAcces
	})
}

// TestFermerCle: removing a key closes the jumps opened with it.
func TestFermerCle(t *testing.T) {
	b := nouveauBanc(t)
	c, err := b.client(t, "lea", b.lea).Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	lireBanniere(t, c)
	if n := b.s.FermerCle(1, "SHA256:autre"); n != 0 {
		t.Fatalf("autre clé : %d fermés", n)
	}
	if n := b.s.FermerCle(1, ssh.FingerprintSHA256(b.lea.PublicKey())); n != 1 {
		t.Fatalf("%d fermés", n)
	}
	c.SetReadDeadline(time.Now().Add(echeance(t)))
	if _, err := io.ReadAll(c); err != nil {
		t.Fatal(err)
	}
}

// TestFermerCleConnexion: removing a key also closes the SSH connections
// authenticated with it, not those of another key.
func TestFermerCleConnexion(t *testing.T) {
	b := nouveauBanc(t)
	autre := cleTest(t)
	b.ajouterCle(t, 1, autre)
	c1 := b.client(t, "lea", b.lea)
	c2 := b.client(t, "lea", autre)
	// The client's handshake ends before the server records the
	// connection: closing the key earlier would find nothing to close.
	attendreQue(t, func() bool { return b.connexionsDe(1) == 2 })
	b.s.FermerCle(1, ssh.FingerprintSHA256(b.lea.PublicKey()))
	attendreQue(t, func() bool { _, _, err := c1.SendRequest("keepalive@openssh.com", true, nil); return err != nil })
	if _, _, err := c2.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("autre clé : %v", err)
	}
}

// TestFermerCompte: a disabled account loses its jumps and its SSH
// connections; those of others stay.
func TestFermerCompte(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET tous_sites = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	cLea := b.client(t, "lea", b.lea)
	r, err := cLea.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	lireBanniere(t, r)
	cMarc := b.client(t, "marc", b.marc)
	b.s.FermerCompte(1)
	attendreQue(t, func() bool { _, _, err := cLea.SendRequest("keepalive@openssh.com", true, nil); return err != nil })
	if _, _, err := cMarc.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("Marc : %v", err)
	}
	attendreQue(t, func() bool {
		var raison string
		b.d.DB.QueryRow(`SELECT IFNULL(raison_fin, '') FROM rebonds_ssh WHERE utilisateur_id = 1`).Scan(&raison)
		return raison == raisonAcces
	})
}

// TestArretAttendLesRebonds: at shutdown, Servir only returns once the
// open jumps are closed and their end written in the database.
func TestArretAttendLesRebonds(t *testing.T) {
	b := nouveauBanc(t)
	cl := b.client(t, "lea", b.lea)
	conn, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	if l := lireBanniere(t, conn); l != banniere {
		t.Fatalf("bannière %q", l)
	}
	b.arreter()
	var n int
	if err := b.d.DB.QueryRow(`SELECT COUNT(*) FROM rebonds_ssh WHERE fin IS NOT NULL AND raison_fin = ?`, raisonArret).Scan(&n); err != nil || n != 1 {
		var raisons []string
		lignes, _ := b.d.DB.Query(`SELECT IFNULL(raison_fin, '') FROM rebonds_ssh`)
		for lignes != nil && lignes.Next() {
			var r string
			lignes.Scan(&r)
			raisons = append(raisons, r)
		}
		t.Fatalf("%d rebond(s) clos à l'arrêt (raisons %q) : %v", n, raisons, err)
	}
}

// brut opens a TCP connection from the given local address and reads the
// hub's first line: its SSH version if it keeps the connection in
// handshake, nothing (EOF) if it closes it at once.
func (b *banc) brut(t *testing.T, locale string) (net.Conn, string) {
	t.Helper()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(locale)}}
	c, err := d.Dial("tcp", b.adresse)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(echeance(t)))
	l, _ := bufio.NewReader(c).ReadString('\n')
	return c, l
}

// TestPlafondNonAuthentifiees: the connections not yet authenticated are
// capped per address and in total; beyond that, the hub closes before
// the handshake. A slot is freed when the connection closes or
// authenticates.
func TestPlafondNonAuthentifiees(t *testing.T) {
	ancienAdresse, ancienTotal := attentesParAdresse, attentesMax
	attentesParAdresse, attentesMax = 2, 3
	t.Cleanup(func() { attentesParAdresse, attentesMax = ancienAdresse, ancienTotal })
	b := nouveauBanc(t)
	garde := func(c net.Conn, l string) bool { return strings.HasPrefix(l, "SSH-2.0-Relais") }

	c1, l := b.brut(t, "127.0.0.1")
	if !garde(c1, l) {
		t.Fatalf("première : %q", l)
	}
	if c, l := b.brut(t, "127.0.0.1"); !garde(c, l) {
		t.Fatalf("deuxième : %q", l)
	}
	if c, l := b.brut(t, "127.0.0.1"); garde(c, l) {
		t.Fatal("troisième de la même adresse gardée")
	}
	if c, l := b.brut(t, "127.0.0.2"); !garde(c, l) {
		t.Fatalf("autre adresse : %q", l)
	}
	if c, l := b.brut(t, "127.0.0.3"); garde(c, l) {
		t.Fatal("au-delà du plafond global")
	}
	// A closed connection gives back its slot.
	c1.Close()
	attendreQue(t, func() bool { c, l := b.brut(t, "127.0.0.3"); return garde(c, l) })
}

// TestPlafondRenduALAuthentification: an authenticated connection no
// longer counts toward the ceiling.
func TestPlafondRenduALAuthentification(t *testing.T) {
	ancienAdresse, ancienTotal := attentesParAdresse, attentesMax
	attentesParAdresse, attentesMax = 1, 1
	t.Cleanup(func() { attentesParAdresse, attentesMax = ancienAdresse, ancienTotal })
	b := nouveauBanc(t)
	b.client(t, "lea", b.lea)
	// The workstation knows it is authenticated a little before the hub gives
	// back the slot.
	attendreQue(t, func() bool {
		b.s.attente.mu.Lock()
		defer b.s.attente.mu.Unlock()
		return b.s.attente.total == 0
	})
	b.client(t, "lea", b.lea)
}
