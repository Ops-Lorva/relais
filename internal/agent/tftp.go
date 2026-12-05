package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// TFTP (RFC 1350) et ses options blksize, tsize, timeout (RFC 2347–2349).
const (
	tftpRRQ   = 1
	tftpWRQ   = 2
	tftpDATA  = 3
	tftpACK   = 4
	tftpERROR = 5
	tftpOACK  = 6

	// Codes d'erreur.
	tftpIntrouvable = 1
	tftpAcces       = 2
	tftpPlein       = 3
	tftpIllegal     = 4
	tftpExiste      = 6

	blocDefaut      = 512
	blocMax         = 8192 // au-delà, la fragmentation IP coûte plus qu'elle ne rapporte
	delaiTFTP       = 3 * time.Second
	essaisTFTP      = 5
	TailleMaxDepot  = 64 << 20
	tailleRequeteMx = 1024
)

// ServirTFTP sert les fichiers de f en TFTP sur adresse (« :69 ») et reçoit
// les dépôts des équipements dans depots, jusqu'à l'annulation de ctx. Les
// requêtes arrivées par le tunnel (relais0) sont ignorées.
func ServirTFTP(ctx context.Context, adresse string, f *Fichiers, depots string) error {
	a, err := net.ResolveUDPAddr("udp4", adresse)
	if err != nil {
		return err
	}
	c, err := net.ListenUDP("udp4", a)
	if err != nil {
		return err
	}
	return servirTFTP(ctx, c, f, depots)
}

// ServirTFTPSur est ServirTFTP sur une socket déjà ouverte (port choisi
// par le système), qu'il ferme à la fin.
func ServirTFTPSur(ctx context.Context, c *net.UDPConn, f *Fichiers, depots string) error {
	return servirTFTP(ctx, c, f, depots)
}

// surLeTunnel dit si un paquet reçu sur l'interface ifindex, à l'adresse
// local, est arrivé par le tunnel ; remplacé en test.
var surLeTunnel = func(ifindex int, local netip.Addr) bool {
	i, err := net.InterfaceByIndex(ifindex)
	return err == nil && i.Name == NomInterface
}

// servirTFTP sert sur c, qu'il ferme à la fin.
func servirTFTP(ctx context.Context, c *net.UDPConn, f *Fichiers, depots string) error {
	defer c.Close()
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var errOpt error
	if err := rc.Control(func(fd uintptr) {
		errOpt = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_PKTINFO, 1)
	}); err != nil {
		return err
	}
	if errOpt != nil {
		return errOpt
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	var transferts sync.WaitGroup
	defer transferts.Wait()
	b := make([]byte, tailleRequeteMx)
	oob := make([]byte, unix.CmsgSpace(unix.SizeofInet4Pktinfo))
	for {
		n, noob, _, client, err := c.ReadMsgUDPAddrPort(b, oob)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue
		}
		ifindex, local := pktinfo(oob[:noob])
		if surLeTunnel(ifindex, local) {
			continue
		}
		req := append([]byte(nil), b[:n]...)
		transferts.Add(1)
		go func() {
			defer transferts.Done()
			traiterTFTP(ctx, req, local, client, f, depots)
		}()
	}
}

// pktinfo rend l'interface et l'adresse locale d'un paquet reçu.
func pktinfo(oob []byte) (int, netip.Addr) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return 0, netip.Addr{}
	}
	for _, m := range msgs {
		// struct in_pktinfo : ipi_ifindex, ipi_spec_dst, ipi_addr.
		if m.Header.Level == unix.IPPROTO_IP && m.Header.Type == unix.IP_PKTINFO && len(m.Data) >= unix.SizeofInet4Pktinfo {
			// L'adresse de destination, sauf diffusion : l'adresse locale.
			local := netip.AddrFrom4([4]byte(m.Data[8:12]))
			if !local.IsGlobalUnicast() && !local.IsLoopback() {
				local = netip.AddrFrom4([4]byte(m.Data[4:8]))
			}
			return int(int32(binary.NativeEndian.Uint32(m.Data))), local
		}
	}
	return 0, netip.Addr{}
}

// requeteTFTPLue est un RRQ ou un WRQ décodé.
type requeteTFTPLue struct {
	op      uint16
	nom     string
	options map[string]string // noms en minuscules
}

func lireRequeteTFTP(b []byte) (requeteTFTPLue, error) {
	var r requeteTFTPLue
	if len(b) < 4 {
		return r, errors.New("requête trop courte")
	}
	r.op = binary.BigEndian.Uint16(b)
	if r.op != tftpRRQ && r.op != tftpWRQ {
		return r, errors.New("opération inconnue")
	}
	if b[len(b)-1] != 0 {
		return r, errors.New("requête mal terminée")
	}
	champs := strings.Split(string(b[2:len(b)-1]), "\x00")
	if len(champs) < 2 || len(champs)%2 != 0 {
		return r, errors.New("requête mal formée")
	}
	r.nom = champs[0]
	// netascii est servi tel quel : configurations et images sont du texte
	// Unix ou du binaire.
	if m := strings.ToLower(champs[1]); m != "octet" && m != "netascii" {
		return r, errors.New("mode non pris en charge")
	}
	r.options = map[string]string{}
	for i := 2; i < len(champs); i += 2 {
		r.options[strings.ToLower(champs[i])] = champs[i+1]
	}
	return r, nil
}

// transfertTFTP est un échange avec un client, sur sa propre socket.
type transfertTFTP struct {
	c      *net.UDPConn
	bloc   int
	delai  time.Duration
	tampon []byte
}

func paquetErreur(code uint16, msg string) []byte {
	b := binary.BigEndian.AppendUint16([]byte{0, tftpERROR}, code)
	return append(append(b, msg...), 0)
}

func (t *transfertTFTP) erreur(code uint16, msg string) { t.c.Write(paquetErreur(code, msg)) }

// options négocie blksize, tsize et timeout ; rend le OACK, nil si aucune
// option n'est reconnue. tailleFichier < 0 : tsize vient du client.
func (t *transfertTFTP) options(r requeteTFTPLue, tailleFichier int64) []byte {
	var acc [][2]string
	for _, k := range []string{"blksize", "tsize", "timeout"} {
		v, ok := r.options[k]
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "blksize":
			if n < 8 {
				continue
			}
			t.bloc = int(min(n, blocMax))
			acc = append(acc, [2]string{k, strconv.Itoa(t.bloc)})
		case "tsize":
			if tailleFichier >= 0 {
				v = strconv.FormatInt(tailleFichier, 10)
			}
			acc = append(acc, [2]string{k, v})
		case "timeout":
			if n < 1 || n > 255 {
				continue
			}
			t.delai = time.Duration(n) * time.Second
			acc = append(acc, [2]string{k, v})
		}
	}
	if len(acc) == 0 {
		return nil
	}
	b := []byte{0, tftpOACK}
	for _, o := range acc {
		b = append(append(append(append(b, o[0]...), 0), o[1]...), 0)
	}
	return b
}

// echanger envoie p et attend le paquet qui satisfait accepter, en
// renvoyant p à chaque délai écoulé ; les autres paquets sont ignorés.
func (t *transfertTFTP) echanger(ctx context.Context, p []byte, accepter func([]byte) (bool, error)) ([]byte, error) {
	for essai := 0; essai < essaisTFTP; essai++ {
		if _, err := t.c.Write(p); err != nil {
			return nil, err
		}
		limite := time.Now().Add(t.delai)
		for {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			t.c.SetReadDeadline(limite)
			n, err := t.c.Read(t.tampon)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				return nil, err
			}
			r := t.tampon[:n]
			if len(r) >= 4 && binary.BigEndian.Uint16(r) == tftpERROR {
				return nil, fmt.Errorf("erreur du client : %s", bytes.TrimRight(r[4:], "\x00"))
			}
			ok, err := accepter(r)
			if err != nil {
				return nil, err
			}
			if ok {
				return r, nil
			}
		}
	}
	return nil, errors.New("pas de réponse du client")
}

func ackDe(bloc uint16) func([]byte) (bool, error) {
	return func(r []byte) (bool, error) {
		return len(r) >= 4 && binary.BigEndian.Uint16(r) == tftpACK && binary.BigEndian.Uint16(r[2:]) == bloc, nil
	}
}

// traiterTFTP sert une requête reçue sur l'adresse locale local.
func traiterTFTP(ctx context.Context, b []byte, local netip.Addr, client netip.AddrPort, f *Fichiers, depots string) {
	lien := &net.UDPAddr{}
	if local.IsValid() && !local.IsUnspecified() {
		lien.IP = local.AsSlice()
	}
	c, err := net.DialUDP("udp4", lien, net.UDPAddrFromAddrPort(client))
	if err != nil && lien.IP != nil {
		// Adresse de diffusion d'un sous-réseau : laisser choisir le noyau.
		c, err = net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(client))
	}
	if err != nil {
		log.Printf("tftp %s : %v", client, err)
		return
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	t := &transfertTFTP{c: c, bloc: blocDefaut, delai: delaiTFTP, tampon: make([]byte, blocMax+4)}

	r, err := lireRequeteTFTP(b)
	if err != nil {
		t.erreur(tftpIllegal, err.Error())
		return
	}
	if r.op == tftpRRQ {
		n, err := t.envoyer(ctx, r, f)
		if err != nil {
			log.Printf("tftp %s : lecture de %q : %v (%d octets)", client.Addr(), r.nom, err, n)
			return
		}
		log.Printf("tftp %s : lecture de %q, %d octets", client.Addr(), r.nom, n)
		return
	}
	nom, n, err := t.recevoir(ctx, r, depots)
	if err != nil {
		log.Printf("tftp %s : dépôt de %q : %v (%d octets)", client.Addr(), r.nom, err, n)
		return
	}
	log.Printf("tftp %s : dépôt de %q dans %s, %d octets", client.Addr(), r.nom, nom, n)
	f.Depose(nom, client.Addr().Unmap().String())
}

// envoyer sert un RRQ ; les numéros de bloc repartent de 0 après 65 535.
func (t *transfertTFTP) envoyer(ctx context.Context, r requeteTFTPLue, f *Fichiers) (int64, error) {
	chemin, ok := f.Servi(r.nom, time.Now())
	if !ok {
		t.erreur(tftpIntrouvable, "File not found")
		return 0, errors.New("non servi")
	}
	fic, err := ouvrirLecture(chemin)
	if err != nil {
		t.erreur(tftpIntrouvable, "File not found")
		return 0, err
	}
	defer fic.Close()
	st, err := fic.Stat()
	if err != nil {
		t.erreur(tftpAcces, "Access violation")
		return 0, err
	}
	if oack := t.options(r, st.Size()); oack != nil {
		if _, err := t.echanger(ctx, oack, ackDe(0)); err != nil {
			return 0, err
		}
	}
	donnees := make([]byte, 4+t.bloc)
	var envoye int64
	for bloc := uint16(1); ; bloc++ {
		n, err := io.ReadFull(fic, donnees[4:])
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			t.erreur(tftpAcces, "Read error")
			return envoye, err
		}
		binary.BigEndian.PutUint16(donnees, tftpDATA)
		binary.BigEndian.PutUint16(donnees[2:], bloc)
		if _, err := t.echanger(ctx, donnees[:4+n], ackDe(bloc)); err != nil {
			return envoye, err
		}
		envoye += int64(n)
		if n < t.bloc {
			return envoye, nil
		}
	}
}

// recevoir reçoit un WRQ dans depots, sous un nom assaini, sans jamais
// écraser un dépôt existant ; rend le nom donné.
func (t *transfertTFTP) recevoir(ctx context.Context, r requeteTFTPLue, depots string) (string, int64, error) {
	if v, ok := r.options["tsize"]; ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > TailleMaxDepot {
			t.erreur(tftpPlein, "Disk full or allocation exceeded")
			return "", 0, errors.New("trop gros")
		}
	}
	fic, nom, err := creerDepot(depots, nomDepot(r.nom), time.Now())
	if err != nil {
		t.erreur(tftpAcces, "Access violation")
		return "", 0, err
	}
	n, err := t.recevoirDans(ctx, r, fic)
	if errF := fic.Close(); err == nil {
		err = errF
	}
	if err != nil {
		// Un dépôt incomplet est gardé à part, jamais pris pour complet.
		os.Rename(filepath.Join(depots, nom), filepath.Join(depots, nom+".incomplet"))
		return nom, n, err
	}
	return nom, n, nil
}

func (t *transfertTFTP) recevoirDans(ctx context.Context, r requeteTFTPLue, fic *os.File) (int64, error) {
	reponse := t.options(r, -1)
	if reponse == nil {
		reponse = binary.BigEndian.AppendUint16([]byte{0, tftpACK}, 0)
	}
	var recu int64
	for bloc := uint16(1); ; bloc++ {
		p, err := t.echanger(ctx, reponse, func(p []byte) (bool, error) {
			return len(p) >= 4 && binary.BigEndian.Uint16(p) == tftpDATA && binary.BigEndian.Uint16(p[2:]) == bloc && len(p)-4 <= t.bloc, nil
		})
		if err != nil {
			return recu, err
		}
		d := p[4:]
		if recu+int64(len(d)) > TailleMaxDepot {
			t.erreur(tftpPlein, "Disk full or allocation exceeded")
			return recu, errors.New("trop gros")
		}
		if _, err := fic.Write(d); err != nil {
			t.erreur(tftpPlein, "Disk full or allocation exceeded")
			return recu, err
		}
		recu += int64(len(d))
		reponse = binary.BigEndian.AppendUint16([]byte{0, tftpACK}, bloc)
		if len(d) < t.bloc {
			if err := fic.Sync(); err != nil {
				return recu, err
			}
			// Dernier ACK, renvoyé une fois si le client répète son bloc.
			t.c.Write(reponse)
			return recu, nil
		}
	}
}

// nomDepot ramène le nom demandé par l'équipement à un nom de fichier sûr :
// dernier élément du chemin, caractères hors [A-Za-z0-9._-] remplacés.
func nomDepot(demande string) string {
	demande = strings.ReplaceAll(demande, `\`, "/")
	if i := strings.LastIndexByte(demande, '/'); i >= 0 {
		demande = demande[i+1:]
	}
	nom := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, demande)
	nom = strings.TrimLeft(nom, ".")
	if len(nom) > 128 {
		nom = nom[:128]
	}
	if nom == "" {
		nom = "depot"
	}
	return nom
}

// creerDepot crée depots/nom, ou nom-<horodatage>[-n] s'il existe déjà.
func creerDepot(depots, nom string, maintenant time.Time) (*os.File, string, error) {
	essai := nom
	for i := 0; i < 100; i++ {
		f, err := os.OpenFile(filepath.Join(depots, essai), os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err == nil {
			return f, essai, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
		essai = nom + "-" + maintenant.Format("20060102T150405")
		if i > 0 {
			essai += "-" + strconv.Itoa(i)
		}
	}
	return nil, "", errors.New("trop de dépôts du même nom")
}

// ouvrirLecture ouvre un fichier régulier du cache, sans suivre de lien.
func ouvrirLecture(chemin string) (*os.File, error) {
	return agentclient.OuvrirFichier(chemin, os.O_RDONLY, 0)
}
