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

// banniere est la première ligne du faux sshd du boîtier.
const banniere = "SSH-2.0-FauxSSHD"

// banc est un hub de test : base avec deux sites, un boîtier Relais-01
// (site 1, en ligne, IP de tunnel 10.77.0.2), Léa (technicienne du
// site 1) et Marc (technicien du site 2), chacun avec sa clé ; le
// serveur SSH écoute sur une adresse locale. Les flux ouverts sur le
// boîtier aboutissent à un faux sshd qui envoie sa bannière puis renvoie
// ce qu'il reçoit.
type banc struct {
	d       *app.Deps
	s       *Serveur
	adresse string
	lea     ssh.Signer
	marc    ssh.Signer

	arreter func() // arrête le serveur et attend la fin de Servir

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
	// Servir rend la main avant que la base ne soit fermée.
	t.Cleanup(b.arreter)
	b.s, b.adresse = s, ln.Addr().String()
	return b
}

// fauxSSHD tient le rôle du sshd du boîtier.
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

// nombreOuverts rend le nombre de flux ouverts sur le boîtier.
func (b *banc) nombreOuverts() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.ouverts)
}

// connecter ouvre une connexion SSH au hub avec les méthodes données.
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

// lireBanniere lit la première ligne reçue par le rebond.
func lireBanniere(t *testing.T, c net.Conn) string {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(echeance(t)))
	l, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("bannière : %v", err)
	}
	return strings.TrimSpace(l)
}

// echeance borne une attente par l'échéance du binaire de test.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return time.Minute
	}
	return time.Until(d) * 9 / 10
}

func attendreQue(t *testing.T, ok func() bool) {
	t.Helper()
	fin := time.Now().Add(echeance(t))
	for !ok() {
		if time.Now().After(fin) {
			t.Fatal("condition jamais remplie")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRebondOK : Léa rebondit vers son boîtier par son identifiant court,
// son e-mail, le nom du boîtier dans une autre casse ou son IP de tunnel ;
// le hub ouvre un flux tcp vers le sshd du boîtier et relaie les octets.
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

// TestSSHSeulementRebond : mot de passe et clavier interactif refusés ;
// avec une clé, ni session, ni exec, ni tcpip-forward, ni direct-tcpip
// vers une autre cible que le port 22 d'un boîtier.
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

// TestRebondAutreSite : Marc, sans droit sur le site du boîtier, se
// connecte au hub mais n'obtient aucun flux vers le boîtier.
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
	// Le boîtier passe sur le site de Marc : le rebond suivant passe,
	// sans reconnexion (droits relus à l'ouverture du canal).
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	conn, err := cl.Dial("tcp", "relais-01:22")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

// TestRebondSansSite : un boîtier sans site n'est joignable que des
// admins ; Léa, technicienne, perd le rebond (I2).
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

// TestRebondAgentTropAncien : un agent 0.3.1 ne sert pas le flux tcp ; le
// rebond est refusé d'emblée avec le bon motif, sans demander de flux.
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

// TestRebondBoitierRevoque : un boîtier révoqué n'est plus une cible.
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

// TestDixRebondsAuPlus : le onzième rebond simultané d'un utilisateur est
// refusé ; il repasse dès qu'un rebond se ferme.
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

// TestFermerUtilisateur : le Serveur ferme les rebonds de l'utilisateur
// vers les boîtiers que garder refuse, et eux seuls.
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
	// Celui de Marc reste ouvert.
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

// TestFermerCle : retirer une clé ferme les rebonds ouverts avec elle.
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

// TestFermerCleConnexion : retirer une clé ferme aussi les connexions SSH
// authentifiées avec elle, pas celles d'une autre clé.
func TestFermerCleConnexion(t *testing.T) {
	b := nouveauBanc(t)
	autre := cleTest(t)
	b.ajouterCle(t, 1, autre)
	c1 := b.client(t, "lea", b.lea)
	c2 := b.client(t, "lea", autre)
	b.s.FermerCle(1, ssh.FingerprintSHA256(b.lea.PublicKey()))
	attendreQue(t, func() bool { _, _, err := c1.SendRequest("keepalive@openssh.com", true, nil); return err != nil })
	if _, _, err := c2.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("autre clé : %v", err)
	}
}

// TestFermerCompte : un compte désactivé perd ses rebonds et ses
// connexions SSH ; ceux des autres restent.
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

// TestArretAttendLesRebonds : à l'arrêt, Servir ne rend la main qu'une
// fois les rebonds ouverts fermés et leur fin écrite en base.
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

// brut ouvre une connexion TCP depuis l'adresse locale donnée et lit la
// première ligne du hub : sa version SSH s'il garde la connexion en
// poignée de main, rien (EOF) s'il la ferme aussitôt.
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

// TestPlafondNonAuthentifiees : les connexions pas encore authentifiées
// sont plafonnées par adresse et en tout ; au-delà, le hub ferme avant
// la poignée de main. Une place se libère quand la connexion se ferme
// ou s'authentifie.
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
	// Une connexion fermée rend sa place.
	c1.Close()
	attendreQue(t, func() bool { c, l := b.brut(t, "127.0.0.3"); return garde(c, l) })
}

// TestPlafondRenduALAuthentification : une connexion authentifiée ne
// compte plus dans le plafond.
func TestPlafondRenduALAuthentification(t *testing.T) {
	ancienAdresse, ancienTotal := attentesParAdresse, attentesMax
	attentesParAdresse, attentesMax = 1, 1
	t.Cleanup(func() { attentesParAdresse, attentesMax = ancienAdresse, ancienTotal })
	b := nouveauBanc(t)
	b.client(t, "lea", b.lea)
	// Le poste se sait authentifié un peu avant que le hub ne rende la place.
	attendreQue(t, func() bool {
		b.s.attente.mu.Lock()
		defer b.s.attente.mu.Unlock()
		return b.s.attente.total == 0
	})
	b.client(t, "lea", b.lea)
}
