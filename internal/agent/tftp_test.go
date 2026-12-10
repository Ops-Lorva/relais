package agent

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// cacheDirect places contenu into f's cache under nom, served until
// jusqua, without going through the hub.
func cacheDirect(t *testing.T, f *Fichiers, nom string, contenu []byte, jusqua time.Time) {
	t.Helper()
	s := sha512.Sum512(contenu)
	m := md5.Sum(contenu)
	p := agentproto.FichierPreparer{ID: 1, Nom: nom, Taille: int64(len(contenu)), SHA512: hex.EncodeToString(s[:]), MD5: hex.EncodeToString(m[:]), Jusqua: jusqua.Unix()}
	nomCache := p.SHA512[:16] + "-" + nom
	if err := os.WriteFile(filepath.Join(f.dossier, dossierCache, nomCache), contenu, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.retenir(p, nomCache); err != nil {
		t.Fatal(err)
	}
}

func fichiersVides(t *testing.T) (*Fichiers, string) {
	t.Helper()
	dir := t.TempDir()
	f, err := OuvrirFichiers(dir, nil, func() string { return "" }, "")
	if err != nil {
		t.Fatal(err)
	}
	return f, dir
}

// lancerTFTP serves f over TFTP on 127.0.0.1 and returns the listening
// address.
func lancerTFTP(t *testing.T, f *Fichiers, depots string) netip.AddrPort {
	t.Helper()
	fen := fenetres.Nouvelles()
	fen.Ouvrir("h-test", "ssh:127.0.0.1", time.Now())
	return lancerTFTPAvec(t, f, depots, fen)
}

// lancerTFTPAvec is lancerTFTP with a given window registry.
func lancerTFTPAvec(t *testing.T, f *Fichiers, depots string, fen *fenetres.Fenetres) netip.AddrPort {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, fin := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- ServirTFTPSur(ctx, c, f, depots, fen) }()
	t.Cleanup(func() {
		fin()
		if err := <-fini; err != nil {
			t.Errorf("servirTFTP : %v", err)
		}
	})
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}

// erreurTFTP is an ERROR packet received by the test client.
type erreurTFTP struct {
	code uint16
	msg  string
}

func (e *erreurTFTP) Error() string { return "tftp " + strconv.Itoa(int(e.code)) + " : " + e.msg }

var errSansReponse = errors.New("pas de réponse")

// requeteTFTP builds an RRQ (1) or a WRQ (2).
func requeteTFTP(op uint16, nom, mode string, opts ...string) []byte {
	b := binary.BigEndian.AppendUint16(nil, op)
	for _, s := range append([]string{nom, mode}, opts...) {
		b = append(append(b, s...), 0)
	}
	return b
}

// clientTFTP opens a test socket; the server answers from another port.
func clientTFTP(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func lirePaquet(c *net.UDPConn, delai time.Duration) ([]byte, netip.AddrPort, error) {
	b := make([]byte, 70000)
	c.SetReadDeadline(time.Now().Add(delai))
	n, de, err := c.ReadFromUDPAddrPort(b)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, de, errSansReponse
		}
		return nil, de, err
	}
	return b[:n], de, nil
}

func ackTFTP(bloc uint16) []byte { return binary.BigEndian.AppendUint16([]byte{0, 4}, bloc) }

// lireTFTP performs a complete RRQ and returns the file, the OACK's
// options and the observed block size.
func lireTFTP(t *testing.T, serveur netip.AddrPort, nom string, opts ...string) ([]byte, map[string]string, error) {
	t.Helper()
	c := clientTFTP(t)
	if _, err := c.WriteToUDPAddrPort(requeteTFTP(1, nom, "octet", opts...), serveur); err != nil {
		t.Fatal(err)
	}
	var donnees bytes.Buffer
	oack := map[string]string{}
	blk := 512
	attendu := uint16(1)
	for {
		p, de, err := lirePaquet(c, 5*time.Second)
		if err != nil {
			return nil, nil, err
		}
		switch binary.BigEndian.Uint16(p) {
		case 5:
			return nil, nil, &erreurTFTP{binary.BigEndian.Uint16(p[2:]), strings.TrimRight(string(p[4:]), "\x00")}
		case 6:
			champs := strings.Split(strings.TrimSuffix(string(p[2:]), "\x00"), "\x00")
			for i := 0; i+1 < len(champs); i += 2 {
				oack[champs[i]] = champs[i+1]
			}
			if v, ok := oack["blksize"]; ok {
				blk, _ = strconv.Atoi(v)
			}
			c.WriteToUDPAddrPort(ackTFTP(0), de)
		case 3:
			bloc := binary.BigEndian.Uint16(p[2:])
			if bloc != attendu {
				t.Fatalf("bloc %d reçu, %d attendu", bloc, attendu)
			}
			donnees.Write(p[4:])
			c.WriteToUDPAddrPort(ackTFTP(bloc), de)
			attendu++
			if len(p)-4 > blk {
				t.Fatalf("bloc de %d octets pour blksize %d", len(p)-4, blk)
			}
			if len(p)-4 < blk {
				return donnees.Bytes(), oack, nil
			}
		default:
			t.Fatalf("paquet inattendu %v", p[:4])
		}
	}
}

// ecrireTFTP performs a complete WRQ of contenu under nom.
func ecrireTFTP(t *testing.T, serveur netip.AddrPort, nom string, contenu []byte, opts ...string) error {
	t.Helper()
	c := clientTFTP(t)
	if _, err := c.WriteToUDPAddrPort(requeteTFTP(2, nom, "octet", opts...), serveur); err != nil {
		t.Fatal(err)
	}
	blk := 512
	p, de, err := lirePaquet(c, 5*time.Second)
	if err != nil {
		return err
	}
	switch binary.BigEndian.Uint16(p) {
	case 5:
		return &erreurTFTP{binary.BigEndian.Uint16(p[2:]), strings.TrimRight(string(p[4:]), "\x00")}
	case 6:
		champs := strings.Split(strings.TrimSuffix(string(p[2:]), "\x00"), "\x00")
		for i := 0; i+1 < len(champs); i += 2 {
			if champs[i] == "blksize" {
				blk, _ = strconv.Atoi(champs[i+1])
			}
		}
	case 4:
	default:
		t.Fatalf("réponse au WRQ %v", p[:4])
	}
	bloc := uint16(1)
	for envoye := 0; ; bloc++ {
		fin := min(envoye+blk, len(contenu))
		d := append(binary.BigEndian.AppendUint16([]byte{0, 3}, bloc), contenu[envoye:fin]...)
		c.WriteToUDPAddrPort(d, de)
		p, _, err := lirePaquet(c, 5*time.Second)
		if err != nil {
			return err
		}
		if binary.BigEndian.Uint16(p) == 5 {
			return &erreurTFTP{binary.BigEndian.Uint16(p[2:]), strings.TrimRight(string(p[4:]), "\x00")}
		}
		if binary.BigEndian.Uint16(p) != 4 || binary.BigEndian.Uint16(p[2:]) != bloc {
			t.Fatalf("ACK attendu pour %d : %v", bloc, p)
		}
		if fin-envoye < blk {
			return nil
		}
		envoye = fin
	}
}

func TestRRQBlksize8192(t *testing.T) {
	f, dir := fichiersVides(t)
	contenu := contenuTest(3 << 20)
	cacheDirect(t, f, "c9200.bin", contenu, time.Now().Add(time.Hour))
	serveur := lancerTFTP(t, f, filepath.Join(dir, DossierDepots))

	lu, oack, err := lireTFTP(t, serveur, "c9200.bin", "blksize", "65464", "tsize", "0", "timeout", "2")
	if err != nil {
		t.Fatal(err)
	}
	if oack["blksize"] != "8192" || oack["tsize"] != strconv.Itoa(len(contenu)) || oack["timeout"] != "2" {
		t.Fatalf("OACK %v", oack)
	}
	if !bytes.Equal(lu, contenu) {
		t.Fatalf("contenu différent : %d octets sur %d", len(lu), len(contenu))
	}
	// Without options: blocks of 512, no OACK.
	lu, oack, err = lireTFTP(t, serveur, "c9200.bin")
	if err != nil || !bytes.Equal(lu, contenu) || len(oack) != 0 {
		t.Fatalf("sans option : %v, %d octets, %v", err, len(lu), oack)
	}
}

func TestRRQRepliBlocs(t *testing.T) {
	if testing.Short() {
		t.Skip("long : plus de 65 535 blocs")
	}
	f, dir := fichiersVides(t)
	contenu := contenuTest(65536*512 + 100)
	cacheDirect(t, f, "image.bin", contenu, time.Now().Add(time.Hour))
	serveur := lancerTFTP(t, f, filepath.Join(dir, DossierDepots))
	lu, _, err := lireTFTP(t, serveur, "image.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(lu, contenu) {
		t.Fatalf("contenu différent : %d octets sur %d", len(lu), len(contenu))
	}
}

func TestWRQDepot(t *testing.T) {
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	serveur := lancerTFTP(t, f, depots)
	config := []byte(strings.Repeat("hostname sw-01\n!\n", 400))

	if err := ecrireTFTP(t, serveur, "sw-01-confg", config, "blksize", "1024", "tsize", strconv.Itoa(len(config))); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(depots, "sw-01-confg"))
	if err != nil || !bytes.Equal(b, config) {
		t.Fatalf("dépôt : %v, %d octets", err, len(b))
	}
	// Same name: never overwritten, a second timestamped file.
	if err := ecrireTFTP(t, serveur, "sw-01-confg", []byte("v2\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(depots, "sw-01-confg")); !bytes.Equal(b, config) {
		t.Fatal("dépôt écrasé")
	}
	l, _ := filepath.Glob(filepath.Join(depots, "sw-01-confg*"))
	if len(l) != 2 {
		t.Fatalf("dépôts %v", l)
	}
	// A path is reduced to its last element, in depots/.
	if err := ecrireTFTP(t, serveur, "../../agent.json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(depots, "agent.json")); err != nil {
		t.Fatalf("nom assaini : %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.json")); err == nil {
		t.Fatal("écriture hors de depots/")
	}
	// More than 64 MiB announced: refused right away.
	err = ecrireTFTP(t, serveur, "gros.bin", nil, "tsize", strconv.Itoa(64<<20+1))
	var e *erreurTFTP
	if !errors.As(err, &e) || e.code != 3 {
		t.Fatalf("dépôt trop gros : %v", err)
	}
}

func TestTraverseeRefusee(t *testing.T) {
	f, dir := fichiersVides(t)
	// Very real files outside the cache.
	os.WriteFile(filepath.Join(dir, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(time.Hour))
	serveur := lancerTFTP(t, f, filepath.Join(dir, DossierDepots))
	for _, nom := range []string{"../agent.json", "/etc/passwd", "a\x00b", "fichiers/../agent.json", `..\agent.json`, "", "."} {
		if _, ok := f.Servi(nom, time.Now()); ok {
			t.Fatalf("%q servi", nom)
		}
		_, _, err := lireTFTP(t, serveur, nom)
		var e *erreurTFTP
		if !errors.As(err, &e) {
			t.Fatalf("%q : %v", nom, err)
		}
	}
}

func TestPasSurLeTunnel(t *testing.T) {
	f, dir := fichiersVides(t)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(time.Hour))
	avant := surLeTunnel
	t.Cleanup(func() { surLeTunnel = avant })
	var tunnel atomic.Bool
	tunnel.Store(true)
	vus := make(chan netip.Addr, 4)
	surLeTunnel = func(ifindex int, local netip.Addr) bool {
		vus <- local
		return tunnel.Load()
	}
	serveur := lancerTFTP(t, f, filepath.Join(dir, DossierDepots))

	if _, _, err := lireTFTP(t, serveur, "c9200.bin"); !errors.Is(err, errSansReponse) {
		t.Fatalf("requête par le tunnel servie : %v", err)
	}
	if local := <-vus; local != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("adresse locale vue : %v", local)
	}
	tunnel.Store(false)
	if lu, _, err := lireTFTP(t, serveur, "c9200.bin"); err != nil || string(lu) != "image" {
		t.Fatalf("hors tunnel : %v", err)
	}
}

func TestTFTPHorsFenetre(t *testing.T) {
	f, dir := fichiersVides(t)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(-time.Second))
	serveur := lancerTFTP(t, f, filepath.Join(dir, DossierDepots))
	_, _, err := lireTFTP(t, serveur, "c9200.bin")
	var e *erreurTFTP
	if !errors.As(err, &e) || e.code != 1 {
		t.Fatalf("%v", err)
	}
}

// quotasTest replaces the TFTP drop quotas for the duration of the test.
func quotasTest(t *testing.T, enAttente int, octets int64, parMinute int) {
	t.Helper()
	a, o, p := depotsEnAttenteMax, octetsDepotsMax, wrqParMinute
	depotsEnAttenteMax, octetsDepotsMax, wrqParMinute = enAttente, octets, parMinute
	t.Cleanup(func() { depotsEnAttenteMax, octetsDepotsMax, wrqParMinute = a, o, p })
}

// codeTFTP returns the TFTP error code of err, -1 if it is not one.
func codeTFTP(err error) int {
	var e *erreurTFTP
	if errors.As(err, &e) {
		return int(e.code)
	}
	return -1
}

// TestQuotaDepotsEnAttente: beyond depotsEnAttenteMax drops not yet
// uploaded to the hub, a WRQ is refused (allocation exceeded); drops
// already sent, refused or interrupted do not count (M2).
func TestQuotaDepotsEnAttente(t *testing.T) {
	quotasTest(t, 3, 1<<20, 100)
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	for _, nom := range []string{"a-confg.envoye", "b-confg.refuse", "c-confg.incomplet", "d-confg", "e-confg"} {
		os.WriteFile(filepath.Join(depots, nom), []byte("x"), 0o600)
	}
	serveur := lancerTFTP(t, f, depots)
	if err := ecrireTFTP(t, serveur, "f-confg", []byte("hostname f\n")); err != nil {
		t.Fatalf("troisième dépôt en attente : %v", err)
	}
	if err := ecrireTFTP(t, serveur, "g-confg", []byte("hostname g\n")); codeTFTP(err) != tftpPlein {
		t.Fatalf("quatrième dépôt en attente : %v", err)
	}
	if _, err := os.Stat(filepath.Join(depots, "g-confg")); err == nil {
		t.Fatal("dépôt refusé écrit quand même")
	}
}

// TestQuotaOctetsDepots: the drops not yet acknowledged by the hub do not
// exceed octetsDepotsMax; a drop that would is stopped and kept apart
// (.incomplet), a tsize too large is refused right away. A drop handed to
// the hub (.envoye) no longer counts.
func TestQuotaOctetsDepots(t *testing.T) {
	quotasTest(t, 100, 10_000, 100)
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	os.WriteFile(filepath.Join(depots, "ancien.envoye"), bytes.Repeat([]byte("x"), 50_000), 0o600)
	os.WriteFile(filepath.Join(depots, "attend"), bytes.Repeat([]byte("x"), 6000), 0o600)
	serveur := lancerTFTP(t, f, depots)
	if err := ecrireTFTP(t, serveur, "petit", bytes.Repeat([]byte("p"), 3000)); err != nil {
		t.Fatalf("dans le quota : %v", err)
	}
	if err := ecrireTFTP(t, serveur, "annonce", nil, "tsize", "2000"); codeTFTP(err) != tftpPlein {
		t.Fatalf("tsize au-delà du quota : %v", err)
	}
	if err := ecrireTFTP(t, serveur, "gros", bytes.Repeat([]byte("g"), 2000)); codeTFTP(err) != tftpPlein {
		t.Fatalf("au-delà du quota : %v", err)
	}
	// The server renames after answering.
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(depots, "gros.incomplet")); err == nil {
			break
		}
		if i == 100 {
			t.Fatal("dépôt au-delà du quota non gardé à part")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(depots, "gros")); err == nil {
		t.Fatal("dépôt au-delà du quota pris pour complet")
	}
}

// TestQuotaLibereParLeHub: a drop acknowledged by the hub frees its slot
// right away; the box does not end up refusing everything.
func TestQuotaLibereParLeHub(t *testing.T) {
	quotasTest(t, 100, 10_000, 100)
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	serveur := lancerTFTP(t, f, depots)
	for i := range 5 {
		nom := "sw-" + strconv.Itoa(i)
		if err := ecrireTFTP(t, serveur, nom, bytes.Repeat([]byte("c"), 6000)); err != nil {
			t.Fatalf("dépôt %d : %v", i, err)
		}
		// What televerser does after the hub's 201.
		if err := renommerLibre(filepath.Join(depots, nom), extEnvoye); err != nil {
			t.Fatal(err)
		}
	}
}

// TestConsoleSansAdresseQuota: a window without a known address does not
// lose its single drop when a quota refuses the write.
func TestConsoleSansAdresseQuota(t *testing.T) {
	quotasTest(t, 1, 1<<20, 100)
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	os.WriteFile(filepath.Join(depots, "attend-confg"), []byte("x"), 0o600)
	fen := fenetres.Nouvelles()
	fen.Ouvrir("l-1", "console:console1", time.Now())
	serveur := lancerTFTPAvec(t, f, depots, fen)
	if err := ecrireTFTP(t, serveur, "sw-confg", []byte("hostname sw\n")); codeTFTP(err) != tftpPlein {
		t.Fatalf("dépôt au-delà du quota : %v", err)
	}
	os.Rename(filepath.Join(depots, "attend-confg"), filepath.Join(depots, "attend-confg"+extEnvoye))
	if err := ecrireTFTP(t, serveur, "sw-confg", []byte("hostname sw\n")); err != nil {
		t.Fatalf("dépôt de la fenêtre après le refus : %v", err)
	}
	if err := ecrireTFTP(t, serveur, "sw2-confg", []byte("hostname sw\n")); codeTFTP(err) != tftpAcces {
		t.Fatalf("second dépôt sans adresse : %v", err)
	}
}

// TestPurgeDepots: drops handed to the hub are removed after
// gardeDepotEnvoye (earlier, oldest first, beyond octetsDepotsMax), the
// refused and interrupted ones after gardeDepotRefuse; a pending drop is
// never removed.
func TestPurgeDepots(t *testing.T) {
	quotasTest(t, 100, 10_000, 100)
	dir := t.TempDir()
	maintenant := time.Now()
	ecrire := func(nom string, taille int, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, nom)
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), taille), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, maintenant.Add(-age), maintenant.Add(-age))
	}
	ecrire("vieux.envoye", 10, gardeDepotEnvoye+time.Minute)
	ecrire("recent.envoye", 10, time.Minute)
	ecrire("gros-ancien.1.envoye", 6000, 30*time.Minute)
	ecrire("gros-recent.envoye", 6000, 10*time.Minute)
	ecrire("refuse-vieux.refuse", 10, gardeDepotRefuse+time.Minute)
	ecrire("refuse-recent.refuse", 10, gardeDepotEnvoye+time.Minute)
	ecrire("coupe.incomplet", 10, gardeDepotRefuse+time.Minute)
	ecrire("attend-confg", 10, 1000*time.Hour)
	purgerDepots(dir, maintenant)
	var restent []string
	l, _ := os.ReadDir(dir)
	for _, e := range l {
		restent = append(restent, e.Name())
	}
	attendus := []string{"attend-confg", "gros-recent.envoye", "recent.envoye", "refuse-recent.refuse"}
	if strings.Join(restent, " ") != strings.Join(attendus, " ") {
		t.Fatalf("restent %v, attendus %v", restent, attendus)
	}
}

// TestDebitWRQParSource: an address makes no more than wrqParMinute drops
// per minute; beyond, a clean refusal, without a file created.
func TestDebitWRQParSource(t *testing.T) {
	quotasTest(t, 100, 1<<20, 2)
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	serveur := lancerTFTP(t, f, depots)
	for i := range 2 {
		if err := ecrireTFTP(t, serveur, "sw-"+strconv.Itoa(i), []byte("hostname sw\n")); err != nil {
			t.Fatalf("dépôt %d : %v", i, err)
		}
	}
	if err := ecrireTFTP(t, serveur, "sw-2", []byte("hostname sw\n")); codeTFTP(err) != tftpNonDefini {
		t.Fatalf("troisième dépôt de la minute : %v", err)
	}
	if _, err := os.Stat(filepath.Join(depots, "sw-2")); err == nil {
		t.Fatal("dépôt refusé écrit quand même")
	}
	// Reading is not limited by the drop rate.
	cacheDirect(t, f, "lu.cfg", []byte("x"), time.Now().Add(time.Hour))
	if _, _, err := lireTFTP(t, serveur, "lu.cfg"); err != nil {
		t.Fatalf("lecture : %v", err)
	}
}

// TestWRQHorsFenetre: without an execution in progress expecting it, a
// drop is refused (access violation), nothing is written, at most one
// journal line per period; within an execution's window, it is admitted
// and announced with it (M2 of the v1 audit).
func TestWRQHorsFenetre(t *testing.T) {
	journal := &journalVerrouille{}
	log.SetOutput(journal)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f, dir := fichiersVides(t)
	depots := filepath.Join(dir, DossierDepots)
	fen := fenetres.Nouvelles()
	serveur := lancerTFTPAvec(t, f, depots, fen)
	for i := range 5 {
		if err := ecrireTFTP(t, serveur, "sw-"+strconv.Itoa(i), []byte("hostname sw\n")); codeTFTP(err) != tftpAcces {
			t.Fatalf("dépôt hors fenêtre : %v", err)
		}
	}
	if l, _ := os.ReadDir(depots); len(l) != 0 {
		t.Fatalf("dépôt refusé écrit : %v", l)
	}
	if n := strings.Count(journal.String(), "hors fenêtre"); n != 1 {
		t.Fatalf("%d lignes de refus au journal :\n%s", n, journal.String())
	}
	// An address other than the target: refused too.
	fen.Ouvrir("h-9", "ssh:192.0.2.10", time.Now())
	if err := ecrireTFTP(t, serveur, "sw-a", []byte("x\n")); codeTFTP(err) != tftpAcces {
		t.Fatalf("dépôt d'une autre adresse : %v", err)
	}
	fen.Ajouter("h-9", netip.MustParseAddr("127.0.0.1"))
	if err := ecrireTFTP(t, serveur, "sw-b", []byte("x\n")); err != nil {
		t.Fatalf("dépôt dans la fenêtre : %v", err)
	}
	// The announcement follows the last ACK: wait for it.
	var l []agentproto.FichierDepose
	var err error
	for i := 0; i < 200 && len(l) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
		f.remontee.Lock()
		l, err = f.depotsEnAttente()
		f.remontee.Unlock()
	}
	if err != nil || len(l) != 1 || l[0].Nom != "sw-b" || l[0].Execution != "h-9" {
		t.Fatalf("annonce : %+v %v", l, err)
	}
}

// journalVerrouille is a journal readable while the server writes.
type journalVerrouille struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (j *journalVerrouille) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.Write(p)
}

func (j *journalVerrouille) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.String()
}

// deposerDepuis writes contenu (less than 512 bytes) over TFTP from
// source; without *testing.T, for a goroutine.
func deposerDepuis(source netip.Addr, serveur netip.AddrPort, nom string, contenu []byte) error {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: source.AsSlice()})
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.WriteToUDPAddrPort(requeteTFTP(2, nom, "octet"), serveur); err != nil {
		return err
	}
	p, de, err := lirePaquet(c, 2*time.Second)
	if err != nil {
		return err
	}
	if binary.BigEndian.Uint16(p) == 5 {
		return &erreurTFTP{binary.BigEndian.Uint16(p[2:]), strings.TrimRight(string(p[4:]), "\x00")}
	}
	c.WriteToUDPAddrPort(append([]byte{0, 3, 0, 1}, contenu...), de)
	if p, _, err = lirePaquet(c, 2*time.Second); err != nil {
		return err
	}
	if binary.BigEndian.Uint16(p) != 4 {
		return &erreurTFTP{binary.BigEndian.Uint16(p[2:]), strings.TrimRight(string(p[4:]), "\x00")}
	}
	return nil
}

// TestIntrusPendantSauvegarde (v1 acceptance test, M2): another address
// of the network hammers the port during a backup-config on the console.
// The drop without a known address that it takes before the script
// announces the device is held, then discarded: never uploaded, the
// execution fails (intruder returned by Conclure). The drops of the
// announced device go out. Without an announcement, the device finds the
// slot taken: its copy fails, the script too, and nothing is uploaded.
func TestIntrusPendantSauvegarde(t *testing.T) {
	intrus, equipement := netip.MustParseAddr("127.0.0.66"), netip.MustParseAddr("127.0.0.10")
	mal := bytes.Repeat([]byte("hostname pirate\n"), 25)[:400]
	for _, annonce := range []bool{true, false} {
		f, dir := fichiersVides(t)
		var mu sync.Mutex
		var annonces []agentproto.FichierDepose
		f.Annoncer = func(m agentproto.Message) error {
			var d agentproto.FichierDepose
			m.Lire(&d)
			mu.Lock()
			annonces = append(annonces, d)
			mu.Unlock()
			return nil
		}
		depots := filepath.Join(dir, DossierDepots)
		fen := fenetres.Nouvelles()
		fen.Ouvrir("l-9", "console:console1", time.Now())
		serveur := lancerTFTPAvec(t, f, depots, fen)

		stop := make(chan struct{})
		var pris atomic.Int32
		var g sync.WaitGroup
		g.Add(1)
		go func() {
			defer g.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if deposerDepuis(intrus, serveur, "evil-"+strconv.Itoa(i)+".cfg", mal) == nil {
					pris.Add(1)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
		for limite := time.Now().Add(5 * time.Second); pris.Load() == 0; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(limite) {
				t.Fatal("l'intrus n'a jamais pris la place")
			}
		}
		reussie := true
		if annonce {
			// relais_ip_vers: the announced device drops its two files.
			fen.Ajouter("l-9", equipement)
			for _, nom := range []string{"sw-running.cfg", "sw-startup.cfg"} {
				if err := deposerDepuis(equipement, serveur, nom, []byte("hostname sw\n")); err != nil {
					t.Fatalf("%s : %v", nom, err)
				}
			}
		} else if err := deposerDepuis(equipement, serveur, "sw-running.cfg", []byte("hostname sw\n")); codeTFTP(err) != tftpAcces {
			t.Fatalf("sans annonce, place prise : %v", err)
		} else {
			reussie = false // copy refused: the script fails
		}
		time.Sleep(50 * time.Millisecond)
		close(stop)
		g.Wait()
		fen.Fermer("l-9")
		if got := fen.Conclure("l-9", reussie); annonce && got != intrus {
			t.Fatalf("intrus rendu %v", got)
		}
		if n := pris.Load(); n != 1 {
			t.Fatalf("annonce %v : %d dépôts de l'intrus admis", annonce, n)
		}
		f.RemonterDepots(context.Background())
		mu.Lock()
		for _, d := range annonces {
			if strings.HasPrefix(d.Nom, "evil") || d.Origine == intrus.String() {
				t.Errorf("annonce %v : dépôt de l'intrus remonté : %+v", annonce, d)
			}
		}
		if annonce && len(annonces) != 2 {
			t.Errorf("dépôts de l'équipement : %+v", annonces)
		}
		mu.Unlock()
		l, _ := filepath.Glob(filepath.Join(depots, "evil-*"))
		if len(l) != 1 || !strings.HasSuffix(l[0], extRefuse) {
			t.Errorf("annonce %v : dépôts de l'intrus sur le boîtier %v", annonce, l)
		}
	}
}

// TestRetenuGardeSiReussie: the drop without a known address of the
// device goes out at the end of a successful execution, under its name,
// with its execution, even when the server finishes recording it after
// the conclusion (the client has received the last ACK, the script
// returns).
func TestRetenuGardeSiReussie(t *testing.T) {
	f, dir := fichiersVides(t)
	var mu sync.Mutex
	var annonces []agentproto.FichierDepose
	f.Annoncer = func(m agentproto.Message) error {
		var d agentproto.FichierDepose
		m.Lire(&d)
		mu.Lock()
		annonces = append(annonces, d)
		mu.Unlock()
		return nil
	}
	lues := func() []agentproto.FichierDepose {
		mu.Lock()
		defer mu.Unlock()
		return append([]agentproto.FichierDepose(nil), annonces...)
	}
	depots := filepath.Join(dir, DossierDepots)
	fen := fenetres.Nouvelles()
	fen.Ouvrir("l-10", "console:console1", time.Now())
	serveur := lancerTFTPAvec(t, f, depots, fen)
	if err := ecrireTFTP(t, serveur, "sw-confg", []byte("hostname sw\n")); err != nil {
		t.Fatal(err)
	}
	f.RemonterDepots(context.Background())
	if l := lues(); len(l) != 0 {
		t.Fatalf("remonté avant la fin : %+v", l)
	}
	fen.Fermer("l-10")
	if fen.Conclure("l-10", true).IsValid() {
		t.Fatal("intrus")
	}
	limite := time.Now().Add(5 * time.Second)
	for len(lues()) == 0 && time.Now().Before(limite) {
		time.Sleep(time.Millisecond)
	}
	if l := lues(); len(l) != 1 || l[0].Nom != "sw-confg" || l[0].Execution != "l-10" {
		t.Fatalf("annonces %+v", l)
	}
	if b, err := os.ReadFile(filepath.Join(depots, "sw-confg")); err != nil || string(b) != "hostname sw\n" {
		t.Fatalf("dépôt : %q %v", b, err)
	}
	// Size bounded without a known address.
	fen.Ouvrir("l-11", "console:console1", time.Now())
	if err := ecrireTFTP(t, serveur, "gros.bin", nil, "tsize", strconv.Itoa(TailleMaxSansAdresse+1)); codeTFTP(err) != tftpPlein {
		t.Fatalf("dépôt sans adresse trop gros : %v", err)
	}
}
