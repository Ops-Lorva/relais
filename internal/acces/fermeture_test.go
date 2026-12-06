package acces_test

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/console"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	bruno = &app.Utilisateur{ID: 2, Nom: "Bruno", Role: "admin", TousSites: true}
)

// banc est un hub de test : Relais-01 (site 1, en ligne), Léa
// (technicienne du site 1) et Bruno (admin), chacun avec sa clé SSH ; la
// console et le shell sont servis par de vraies salles, le rebond par un
// vrai serveur SSH, tous deux enregistrés auprès d'acces, qui écoute le
// bus.
type banc struct {
	d        *app.Deps
	salles   *console.Salles
	ssh      *bastion.Serveur
	adresse  string
	cles     map[int64]ssh.Signer
	empreint map[int64]string
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (1, 'Relais-01', 1, '10.77.0.2')`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'Console 1')`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, identifiant) VALUES
			(1, 'lea@example.test', 'Léa', 'technicien', 0, 'x', 0, 'lea'),
			(2, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0, 'bruno')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{d: d, cles: map[int64]ssh.Signer{}, empreint: map[int64]string{}}
	for _, id := range []int64{1, 2} {
		b.cles[id] = cleTest(t)
		pub := b.cles[id].PublicKey()
		b.empreint[id] = ssh.FingerprintSHA256(pub)
		if _, err := d.DB.Exec(`INSERT INTO cles_ssh (utilisateur_id, nom, type, cle, empreinte, ajoutee_le) VALUES (?, 'poste', 'ed25519', ?, ?, 0)`,
			id, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), b.empreint[id]); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Flux = func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		hub, boitier := net.Pipe()
		if o.Type == agentproto.TypeTCP {
			go fauxSSHD(boitier)
		} else {
			go func() { io.Copy(io.Discard, boitier); boitier.Close() }()
		}
		return fluxTest{hub}, nil
	}
	fa.Connecter(1)

	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	b.salles = console.NouvellesSalles(d)
	s, err := bastion.NouveauServeur(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	servi := make(chan struct{})
	go func() { defer close(servi); s.Servir(ctx, ln) }()
	// Servir rend la main, rebonds clos en base, avant que la base ne
	// soit fermée.
	t.Cleanup(func() {
		annuler()
		<-servi
	})
	b.ssh, b.adresse = s, ln.Addr().String()
	acces.Enregistrer(b.salles)
	acces.Enregistrer(b.ssh)
	t.Cleanup(func() {
		acces.Retirer(b.salles)
		acces.Retirer(b.ssh)
	})
	acces.Demarrer(ctx, d)
	return b
}

// fauxSSHD tient le rôle du sshd du boîtier : bannière, puis écho.
func fauxSSHD(c net.Conn) {
	defer c.Close()
	if _, err := io.WriteString(c, "SSH-2.0-FauxSSHD\r\n"); err != nil {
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

// ouverts est ce qu'un utilisateur a d'ouvert sur Relais-01.
type ouverts struct {
	console, shell *console.Client
	client         *ssh.Client
	rebond         net.Conn
	lignes         chan string // lues sur le rebond, fermé à sa fin
}

// ouvrir fait ouvrir à u la console, un shell et un rebond SSH vers
// Relais-01.
func (b *banc) ouvrir(t *testing.T, u *app.Utilisateur, identifiant string) *ouverts {
	t.Helper()
	o := &ouverts{}
	var err error
	if o.console, err = b.salles.Rejoindre(console.Cible{BoitierID: 1, Boitier: "Relais-01", Port: "console1", NomPort: "Console 1"}, u, "fr", 80, 24); err != nil {
		t.Fatal(err)
	}
	if o.shell, err = b.salles.Rejoindre(console.Cible{BoitierID: 1, Boitier: "Relais-01", Type: "shell"}, u, "fr", 80, 24); err != nil {
		t.Fatal(err)
	}
	o.client, err = ssh.Dial("tcp", b.adresse, &ssh.ClientConfig{
		User:            identifiant,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(b.cles[u.ID])},
		HostKeyCallback: ssh.FixedHostKey(b.ssh.CleHote()),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.client.Close() })
	if o.rebond, err = o.client.Dial("tcp", "relais-01:22"); err != nil {
		t.Fatal(err)
	}
	// Les canaux SSH n'ont pas d'échéance de lecture : un lecteur à part.
	o.lignes = make(chan string, 16)
	go func() {
		defer close(o.lignes)
		r := bufio.NewReader(o.rebond)
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			o.lignes <- l
		}
	}()
	if l := ligne(t, o); !strings.HasPrefix(l, "SSH-2.0-FauxSSHD") {
		t.Fatalf("bannière : %q", l)
	}
	t.Cleanup(func() {
		o.console.Quitter()
		o.shell.Quitter()
	})
	return o
}

// fermeClient dit si la sortie du navigateur est fermée, en vidant ce
// qui reste.
func fermeClient(c *console.Client) bool {
	for {
		select {
		case _, ouvert := <-c.Sortie():
			if !ouvert {
				return true
			}
		default:
			return false
		}
	}
}

// ligne rend la ligne suivante lue sur le rebond.
func ligne(t *testing.T, o *ouverts) string {
	t.Helper()
	select {
	case l, ok := <-o.lignes:
		if !ok {
			t.Fatal("rebond fermé")
		}
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("rien lu sur le rebond")
		return ""
	}
}

// rebondFerme dit si le rebond est fermé, en vidant ce qui reste.
func rebondFerme(o *ouverts) bool {
	for {
		select {
		case _, ok := <-o.lignes:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

// connexionFermee dit si la connexion SSH du poste est fermée.
func connexionFermee(c *ssh.Client) bool {
	_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
	return err != nil
}

// tousFermes attend, au plus delai, que console, shell et rebond de o
// soient fermés.
func tousFermes(t *testing.T, o *ouverts, delai time.Duration) {
	t.Helper()
	fin := time.Now().Add(delai)
	for {
		c, s, r := fermeClient(o.console), fermeClient(o.shell), rebondFerme(o)
		if c && s && r {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("après %v : console fermée %v, shell fermé %v, rebond fermé %v", delai, c, s, r)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// toujoursOuverts vérifie que rien de o n'est fermé.
func toujoursOuverts(t *testing.T, o *ouverts) {
	t.Helper()
	if fermeClient(o.console) || fermeClient(o.shell) {
		t.Fatal("console ou shell fermé")
	}
	if _, err := o.rebond.Write([]byte("encore\n")); err != nil {
		t.Fatalf("rebond : %v", err)
	}
	if l := ligne(t, o); l != "encore\n" {
		t.Fatalf("rebond : %q", l)
	}
}

func (b *banc) compter(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := b.d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// attendreJournal attend n lignes « accès perdu » pour l'utilisateur.
func (b *banc) attendreJournal(t *testing.T, nom string, n int) {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for {
		m := b.compter(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.access_closed' AND detail LIKE ? || ' · %'`, nom)
		if m == n {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("journal : %d lignes pour %s, %d attendues", m, nom, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func id(n int64) *int64 { return &n }

// TestDeplacementFerme : Relais-01 passe sur un site que Léa ne voit pas ;
// sa console, son shell et son rebond sont fermés en moins d'une seconde,
// une ligne de journal par terminal fermé.
func TestDeplacementFerme(t *testing.T) {
	b := nouveauBanc(t)
	o := b.ouvrir(t, lea, "lea")
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierDeplace, BoitierID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	tousFermes(t, o, time.Second)
	b.attendreJournal(t, "Léa", 3)
	if n := b.compter(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.access_closed' AND boitier_id = 1 AND acteur = 'Bruno'
		AND detail = 'Léa · boitier.deplace'`); n != 3 {
		t.Fatalf("%d lignes de journal détaillées", n)
	}
	// La connexion SSH reste : Léa peut encore rebondir ailleurs.
	if connexionFermee(o.client) {
		t.Fatal("connexion SSH fermée")
	}
}

// TestDroitsRetiresFerme : le site de Relais-01 est retiré à Léa.
func TestDroitsRetiresFerme(t *testing.T) {
	b := nouveauBanc(t)
	o := b.ouvrir(t, lea, "lea")
	if _, err := b.d.DB.Exec(`UPDATE utilisateur_sites_droits SET retire_le = 1 WHERE utilisateur_id = 1 AND site_id = 1`); err != nil {
		t.Fatal(err)
	}
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, SujetID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	tousFermes(t, o, time.Second)
	b.attendreJournal(t, "Léa", 3)
}

// TestDesactiveFerme : le compte de Léa est désactivé ; tout est fermé,
// la connexion SSH comprise.
func TestDesactiveFerme(t *testing.T) {
	b := nouveauBanc(t)
	o := b.ouvrir(t, lea, "lea")
	if _, err := b.d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDesactive, SujetID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	tousFermes(t, o, time.Second)
	b.attendreJournal(t, "Léa", 3)
	fin := time.Now().Add(time.Second)
	for !connexionFermee(o.client) {
		if time.Now().After(fin) {
			t.Fatal("connexion SSH ouverte")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestCleRetireeFermeRebond : la clé de Léa est retirée ; son rebond et
// sa connexion SSH sont fermés, une nouvelle connexion est refusée ; sa
// console et son shell restent.
func TestCleRetireeFermeRebond(t *testing.T) {
	b := nouveauBanc(t)
	o := b.ouvrir(t, lea, "lea")
	if _, err := b.d.DB.Exec(`UPDATE cles_ssh SET retiree_le = 1 WHERE utilisateur_id = 1`); err != nil {
		t.Fatal(err)
	}
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurCleRetiree, SujetID: id(1), ActeurID: id(1), Acteur: "Léa",
		Detail: map[string]string{"empreinte": b.empreint[1]}})
	fin := time.Now().Add(time.Second)
	for !rebondFerme(o) || !connexionFermee(o.client) {
		if time.Now().After(fin) {
			t.Fatal("rebond ou connexion SSH ouverts")
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.attendreJournal(t, "Léa", 1)
	if fermeClient(o.console) || fermeClient(o.shell) {
		t.Fatal("console ou shell fermé")
	}
	if _, err := ssh.Dial("tcp", b.adresse, &ssh.ClientConfig{
		User:            "lea",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(b.cles[1])},
		HostKeyCallback: ssh.FixedHostKey(b.ssh.CleHote()),
		Timeout:         5 * time.Second,
	}); err == nil {
		t.Fatal("clé retirée acceptée")
	}
}

// TestAdminNonTouche : un admin voit tout ; ni le déplacement du boîtier
// ni un changement de ses droits ne ferme quoi que ce soit.
func TestAdminNonTouche(t *testing.T) {
	b := nouveauBanc(t)
	o := b.ouvrir(t, bruno, "bruno")
	b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`)
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierDeplace, BoitierID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	b.d.DB.Exec(`UPDATE utilisateurs SET tous_sites = 0 WHERE id = 2`)
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, SujetID: id(2), ActeurID: id(2), Acteur: "Bruno"})
	time.Sleep(200 * time.Millisecond)
	toujoursOuverts(t, o)
	if n := b.compter(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.access_closed'`); n != 0 {
		t.Fatalf("%d lignes de journal", n)
	}
	if connexionFermee(o.client) {
		t.Fatal("connexion SSH fermée")
	}
}

// TestDroitParGroupe : Léa n'a plus le site 1 en direct mais par un
// groupe : ses accès restent ouverts ; le groupe archivé, tout se ferme.
func TestDroitParGroupe(t *testing.T) {
	b := nouveauBanc(t)
	g := apptest.AccorderGroupe(t, b.d.DB, 1, "Région Nord", 1)
	if _, err := b.d.DB.Exec(`UPDATE utilisateur_sites_droits SET retire_le = 1 WHERE utilisateur_id = 1 AND site_id = 1`); err != nil {
		t.Fatal(err)
	}
	o := b.ouvrir(t, lea, "lea")
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, SujetID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	time.Sleep(200 * time.Millisecond)
	toujoursOuverts(t, o)
	apptest.ArchiverGroupe(t, b.d.DB, g)
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, SujetID: id(1), ActeurID: id(2), Acteur: "Bruno"})
	tousFermes(t, o, time.Second)
}
