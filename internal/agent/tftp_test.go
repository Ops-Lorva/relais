package agent

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// cacheDirect place contenu dans le cache de f sous nom, servi jusqu'à
// jusqua, sans passer par le hub.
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

// lancerTFTP sert f en TFTP sur 127.0.0.1 et rend l'adresse d'écoute.
func lancerTFTP(t *testing.T, f *Fichiers, depots string) netip.AddrPort {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, fin := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- ServirTFTPSur(ctx, c, f, depots) }()
	t.Cleanup(func() {
		fin()
		if err := <-fini; err != nil {
			t.Errorf("servirTFTP : %v", err)
		}
	})
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}

// erreurTFTP est un paquet ERROR reçu par le client de test.
type erreurTFTP struct {
	code uint16
	msg  string
}

func (e *erreurTFTP) Error() string { return "tftp " + strconv.Itoa(int(e.code)) + " : " + e.msg }

var errSansReponse = errors.New("pas de réponse")

// requeteTFTP construit un RRQ (1) ou un WRQ (2).
func requeteTFTP(op uint16, nom, mode string, opts ...string) []byte {
	b := binary.BigEndian.AppendUint16(nil, op)
	for _, s := range append([]string{nom, mode}, opts...) {
		b = append(append(b, s...), 0)
	}
	return b
}

// clientTFTP ouvre une socket de test ; le serveur répond depuis un autre port.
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

// lireTFTP fait un RRQ complet et rend le fichier, les options du OACK
// et la taille de bloc observée.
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

// ecrireTFTP fait un WRQ complet de contenu sous nom.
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
	// Sans option : blocs de 512, pas de OACK.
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
	// Même nom : jamais d'écrasement, un second fichier horodaté.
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
	// Un chemin est ramené à son dernier élément, dans depots/.
	if err := ecrireTFTP(t, serveur, "../../agent.json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(depots, "agent.json")); err != nil {
		t.Fatalf("nom assaini : %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.json")); err == nil {
		t.Fatal("écriture hors de depots/")
	}
	// Plus de 64 Mio annoncés : refusé d'emblée.
	err = ecrireTFTP(t, serveur, "gros.bin", nil, "tsize", strconv.Itoa(64<<20+1))
	var e *erreurTFTP
	if !errors.As(err, &e) || e.code != 3 {
		t.Fatalf("dépôt trop gros : %v", err)
	}
}

func TestTraverseeRefusee(t *testing.T) {
	f, dir := fichiersVides(t)
	// Des fichiers bien réels hors du cache.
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
