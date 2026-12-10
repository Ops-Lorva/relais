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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// TFTP (RFC 1350) and its blksize, tsize, timeout options (RFC 2347–2349).
const (
	tftpRRQ   = 1
	tftpWRQ   = 2
	tftpDATA  = 3
	tftpACK   = 4
	tftpERROR = 5
	tftpOACK  = 6

	// Error codes.
	tftpNonDefini   = 0
	tftpIntrouvable = 1
	tftpAcces       = 2
	tftpPlein       = 3
	tftpIllegal     = 4
	tftpExiste      = 6

	blocDefaut     = 512
	blocMax        = 8192 // beyond this, IP fragmentation costs more than it brings
	delaiTFTP      = 3 * time.Second
	essaisTFTP     = 5
	TailleMaxDepot = 64 << 20
	// TailleMaxSansAdresse bounds a drop admitted without a known address
	// (console): the size of a configuration that the hub files.
	TailleMaxSansAdresse = 8 << 20
	tailleRequeteMx      = 1024
)

// Quotas of the box's TFTP drops (M2 of the v1 audit), variables for the
// tests: drops not yet uploaded to the hub, bytes of the drops not yet
// acknowledged by the hub (pending, refused, interrupted: an .envoye no
// longer counts), writes per minute and per address, simultaneous writes.
// Beyond them, the WRQ is refused.
var (
	depotsEnAttenteMax       = 32
	octetsDepotsMax    int64 = 256 << 20
	wrqParMinute             = 6
)

const (
	wrqSimultanes = 4
	sourcesMax    = 256 // addresses tracked for the rate
)

// journalRefus: at most one journal line per period for drops refused
// outside a window.
const journalRefus = time.Minute

// quotasDepots holds the windows, the WRQ rate per address and the writes
// in progress of a TFTP server.
type quotasDepots struct {
	depots   string
	fenetres *fenetres.Fenetres // nil: no drop admitted

	mu      sync.Mutex
	actifs  int
	sources map[netip.Addr][]time.Time // WRQs of the last minute
	// Refusals outside a window: last journal line, refusals silenced since.
	refusNote time.Time
	refusTus  int
}

// refuser logs a drop outside a window, one line per journalRefus at most.
func (q *quotasDepots) refuser(source netip.Addr, nom string, maintenant time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.refusNote.IsZero() && maintenant.Sub(q.refusNote) < journalRefus {
		q.refusTus++
		return
	}
	tus := ""
	if q.refusTus > 0 {
		tus = fmt.Sprintf(" (et %d autres refus depuis la dernière ligne)", q.refusTus)
	}
	log.Printf("tftp %s : dépôt de %q refusé : hors fenêtre, aucune action ne l'attend%s", source, nom, tus)
	q.refusNote, q.refusTus = maintenant, 0
}

// errQuota: WRQ refused by a quota (message sent to the device).
type errQuota struct {
	code uint16
	msg  string
}

func (e *errQuota) Error() string { return e.msg }

// prendre reserves a write for source and returns the number of bytes it
// may write, or the refusal; liberer returns the reservation.
func (q *quotasDepots) prendre(source netip.Addr, maintenant time.Time) (int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for a, l := range q.sources {
		l = slices.DeleteFunc(l, func(t time.Time) bool { return maintenant.Sub(t) >= time.Minute })
		if len(l) == 0 {
			delete(q.sources, a)
		} else {
			q.sources[a] = l
		}
	}
	// Table full: an unknown address waits for a slot to free up, without
	// any tracked address being forgotten.
	l, connue := q.sources[source]
	if len(l) >= wrqParMinute || (!connue && len(q.sources) >= sourcesMax) {
		return 0, &errQuota{tftpNonDefini, "Too many requests, try later"}
	}
	if q.actifs >= wrqSimultanes {
		return 0, &errQuota{tftpNonDefini, "Too many transfers, try later"}
	}
	attente, octets, err := occupationDepots(q.depots)
	if err != nil {
		return 0, &errQuota{tftpAcces, "Access violation"}
	}
	if attente >= depotsEnAttenteMax || octets >= octetsDepotsMax {
		return 0, &errQuota{tftpPlein, "Disk full or allocation exceeded"}
	}
	q.sources[source] = append(l, maintenant)
	q.actifs++
	return min(TailleMaxDepot, octetsDepotsMax-octets), nil
}

func (q *quotasDepots) liberer() {
	q.mu.Lock()
	q.actifs--
	q.mu.Unlock()
}

// occupationDepots returns the number of drops not yet uploaded to the
// hub (neither sent, refused nor interrupted) and the bytes of the drops
// the hub has not acknowledged (everything except .envoye).
func occupationDepots(depots string) (int, int64, error) {
	l, err := os.ReadDir(depots)
	if err != nil {
		return 0, 0, err
	}
	attente, octets := 0, int64(0)
	for _, e := range l {
		if !e.Type().IsRegular() {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		if !strings.HasSuffix(e.Name(), extEnvoye) {
			octets += st.Size()
		}
		if depotARemonter(e.Name()) {
			attente++
		}
	}
	return attente, octets, nil
}

// Retention of the drops on the box, counted from the last write
// (renaming does not change it). A drop handed to the hub (.envoye) is
// kept for gardeDepotEnvoye: the local page (Fichiers › dépôts) shows the
// technician on site what the device has just sent, without going
// through the hub; beyond octetsDepotsMax, the oldest go earlier. A drop
// refused by the hub or interrupted is kept for gardeDepotRefuse, for
// diagnosis. A pending drop is never removed.
const (
	gardeDepotEnvoye = time.Hour
	gardeDepotRefuse = 24 * time.Hour
)

// purgerDepots removes from the drops folder what retention no longer
// keeps there; an error is logged.
func purgerDepots(depots string, maintenant time.Time) {
	l, err := os.ReadDir(depots)
	if err != nil {
		log.Printf("dépôts TFTP : purge : %v", err)
		return
	}
	type envoye struct {
		nom    string
		quand  time.Time
		taille int64
	}
	var envoyes []envoye
	var octets int64
	retirer := func(nom string) {
		if err := os.Remove(filepath.Join(depots, nom)); err != nil {
			log.Printf("dépôts TFTP : purge de %q : %v", nom, err)
		}
	}
	for _, e := range l {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		age := maintenant.Sub(st.ModTime())
		switch nom := e.Name(); {
		case strings.HasSuffix(nom, extEnvoye):
			if age >= gardeDepotEnvoye {
				retirer(nom)
				continue
			}
			envoyes = append(envoyes, envoye{nom, st.ModTime(), st.Size()})
			octets += st.Size()
		case strings.HasSuffix(nom, extRefuse), strings.HasSuffix(nom, extIncomplet), strings.HasSuffix(nom, extRetenu):
			if age >= gardeDepotRefuse {
				retirer(nom)
			}
		}
	}
	slices.SortFunc(envoyes, func(a, b envoye) int { return a.quand.Compare(b.quand) })
	for _, e := range envoyes {
		if octets <= octetsDepotsMax {
			break
		}
		retirer(e.nom)
		octets -= e.taille
	}
}

// ServirTFTP serves f's files over TFTP on adresse (":69") and receives
// the devices' drops into depots, until ctx is cancelled. A drop is only
// admitted within a window of fen (execution in progress, address of the
// targeted device); nil: none. Requests that came through the tunnel
// (relais0) are ignored.
func ServirTFTP(ctx context.Context, adresse string, f *Fichiers, depots string, fen *fenetres.Fenetres) error {
	a, err := net.ResolveUDPAddr("udp4", adresse)
	if err != nil {
		return err
	}
	c, err := net.ListenUDP("udp4", a)
	if err != nil {
		return err
	}
	return servirTFTP(ctx, c, f, depots, fen)
}

// ServirTFTPSur is ServirTFTP on an already open socket (port chosen by
// the system), which it closes at the end.
func ServirTFTPSur(ctx context.Context, c *net.UDPConn, f *Fichiers, depots string, fen *fenetres.Fenetres) error {
	return servirTFTP(ctx, c, f, depots, fen)
}

// surLeTunnel says whether a packet received on interface ifindex, at
// address local, came through the tunnel; replaced in tests.
var surLeTunnel = func(ifindex int, local netip.Addr) bool {
	i, err := net.InterfaceByIndex(ifindex)
	return err == nil && i.Name == NomInterface
}

// servirTFTP serves on c, which it closes at the end.
func servirTFTP(ctx context.Context, c *net.UDPConn, f *Fichiers, depots string, fen *fenetres.Fenetres) error {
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
	q := &quotasDepots{depots: depots, fenetres: fen, sources: map[netip.Addr][]time.Time{}}
	fen.SurRetenus(func(r fenetres.Retenu, garder bool) { conclureRetenu(f, depots, r, garder) })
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
			traiterTFTP(ctx, req, local, client, f, q)
		}()
	}
}

// pktinfo returns the interface and the local address of a received packet.
func pktinfo(oob []byte) (int, netip.Addr) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return 0, netip.Addr{}
	}
	for _, m := range msgs {
		// struct in_pktinfo : ipi_ifindex, ipi_spec_dst, ipi_addr.
		if m.Header.Level == unix.IPPROTO_IP && m.Header.Type == unix.IP_PKTINFO && len(m.Data) >= unix.SizeofInet4Pktinfo {
			// The destination address, except broadcast: the local address.
			local := netip.AddrFrom4([4]byte(m.Data[8:12]))
			if !local.IsGlobalUnicast() && !local.IsLoopback() {
				local = netip.AddrFrom4([4]byte(m.Data[4:8]))
			}
			return int(int32(binary.NativeEndian.Uint32(m.Data))), local
		}
	}
	return 0, netip.Addr{}
}

// requeteTFTPLue is a decoded RRQ or WRQ.
type requeteTFTPLue struct {
	op      uint16
	nom     string
	options map[string]string // names in lower case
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
	// netascii is served as is: configurations and images are Unix text or
	// binary.
	if m := strings.ToLower(champs[1]); m != "octet" && m != "netascii" {
		return r, errors.New("mode non pris en charge")
	}
	r.options = map[string]string{}
	for i := 2; i < len(champs); i += 2 {
		r.options[strings.ToLower(champs[i])] = champs[i+1]
	}
	return r, nil
}

// transfertTFTP is an exchange with a client, on its own socket.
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

// options negotiates blksize, tsize and timeout; returns the OACK, nil if
// no option is recognised. tailleFichier < 0: tsize comes from the client.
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

// echanger sends p and waits for the packet that satisfies accepter,
// resending p at each elapsed timeout; other packets are ignored.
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

// traiterTFTP serves a request received on local address local.
func traiterTFTP(ctx context.Context, b []byte, local netip.Addr, client netip.AddrPort, f *Fichiers, q *quotasDepots) {
	lien := &net.UDPAddr{}
	if local.IsValid() && !local.IsUnspecified() {
		lien.IP = local.AsSlice()
	}
	c, err := net.DialUDP("udp4", lien, net.UDPAddrFromAddrPort(client))
	if err != nil && lien.IP != nil {
		// Broadcast address of a subnet: let the kernel choose.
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
	// A drop is only admitted during an action that expects it (M2).
	adm, attendu := q.fenetres.AdmettreDepot(client.Addr().Unmap(), time.Now())
	exec := adm.ID
	if !attendu {
		q.refuser(client.Addr().Unmap(), r.nom, time.Now())
		t.erreur(tftpAcces, "Access violation: no transfer expected")
		return
	}
	place, err := q.prendre(client.Addr().Unmap(), time.Now())
	var refus *errQuota
	if errors.As(err, &refus) {
		// A quota refusal does not consume the single drop of a window without a
		// known address.
		q.fenetres.Rendre(exec)
		t.erreur(refus.code, refus.msg)
		log.Printf("tftp %s : dépôt de %q refusé : %s", client.Addr(), r.nom, refus.msg)
		return
	}
	defer q.liberer()
	// Without a known address (console), any address of the network may have
	// taken the single slot: the drop, bounded, is held under extRetenu until
	// the end of the execution (fenetres.Conclure).
	suffixe := ""
	if adm.SansAdresse {
		place, suffixe = min(place, TailleMaxSansAdresse), extRetenu
	}
	nom, n, err := t.recevoir(ctx, r, q.depots, place, suffixe)
	if err != nil {
		if adm.SansAdresse {
			q.fenetres.Abandonner(exec)
		}
		log.Printf("tftp %s : dépôt de %q : %v (%d octets)", client.Addr(), r.nom, err, n)
		return
	}
	if adm.SansAdresse {
		log.Printf("tftp %s : dépôt de %q dans %s, %d octets, retenu jusqu'à la fin de l'exécution %s", client.Addr(), r.nom, nom, n, exec)
		q.fenetres.Retenir(exec, nom, client.Addr().Unmap())
		return
	}
	log.Printf("tftp %s : dépôt de %q dans %s, %d octets", client.Addr(), r.nom, nom, n)
	f.Depose(nom, client.Addr().Unmap().String(), exec)
}

// conclureRetenu uploads (garder) or discards a held drop at the end of
// its execution: renamed without extRetenu, or with extRefuse (kept for
// gardeDepotRefuse for diagnosis, never uploaded).
func conclureRetenu(f *Fichiers, depots string, r fenetres.Retenu, garder bool) {
	base := strings.TrimSuffix(r.Nom, extRetenu)
	if !garder {
		nom, err := renommerDepot(depots, r.Nom, base+extRefuse)
		if err != nil {
			log.Printf("tftp %s : dépôt %q écarté : %v", r.Source, r.Nom, err)
			return
		}
		log.Printf("tftp %s : dépôt %s écarté (%s) : exécution %s en échec, ou d'une autre adresse que l'équipement", r.Source, base, nom, r.Execution)
		return
	}
	nom, err := renommerDepot(depots, r.Nom, base)
	if err != nil {
		log.Printf("tftp %s : dépôt %q : %v", r.Source, r.Nom, err)
		return
	}
	f.Depose(nom, r.Source.String(), r.Execution)
}

// renommerDepot renames de to vers in depots without overwriting anything
// (vers-1, vers-2… if taken); returns the name given.
func renommerDepot(depots, de, vers string) (string, error) {
	essai := vers
	for i := 1; i < 100; i++ {
		err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(depots, de), unix.AT_FDCWD, filepath.Join(depots, essai), unix.RENAME_NOREPLACE)
		if !errors.Is(err, unix.EEXIST) {
			return essai, err
		}
		essai = vers + "-" + strconv.Itoa(i)
	}
	return "", errors.New("trop de dépôts du même nom")
}

// envoyer serves an RRQ; block numbers restart from 0 after 65,535.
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

// recevoir receives a WRQ into depots, under a sanitized name followed by
// suffixe, without ever overwriting an existing drop, place bytes at
// most; returns the name given.
func (t *transfertTFTP) recevoir(ctx context.Context, r requeteTFTPLue, depots string, place int64, suffixe string) (string, int64, error) {
	if v, ok := r.options["tsize"]; ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > place {
			t.erreur(tftpPlein, "Disk full or allocation exceeded")
			return "", 0, errors.New("trop gros")
		}
	}
	fic, nom, err := creerDepot(depots, nomDepot(r.nom), suffixe, time.Now())
	if err != nil {
		t.erreur(tftpAcces, "Access violation")
		return "", 0, err
	}
	n, err := t.recevoirDans(ctx, r, fic, place)
	if errF := fic.Close(); err == nil {
		err = errF
	}
	if err != nil {
		// An incomplete drop is kept apart, never taken as complete.
		os.Rename(filepath.Join(depots, nom), filepath.Join(depots, nom+".incomplet"))
		return nom, n, err
	}
	return nom, n, nil
}

func (t *transfertTFTP) recevoirDans(ctx context.Context, r requeteTFTPLue, fic *os.File, place int64) (int64, error) {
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
		if recu+int64(len(d)) > place {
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
			// Last ACK, resent once if the client repeats its block.
			t.c.Write(reponse)
			return recu, nil
		}
	}
}

// nomDepot reduces the name requested by the device to a safe file name:
// last element of the path, characters outside [A-Za-z0-9._-] replaced.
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

// creerDepot creates depots/nom+suffixe, or nom-<timestamp>[-n]+suffixe
// if it already exists.
func creerDepot(depots, nom, suffixe string, maintenant time.Time) (*os.File, string, error) {
	essai := nom + suffixe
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
		essai += suffixe
	}
	return nil, "", errors.New("trop de dépôts du même nom")
}

// ouvrirLecture opens a regular file of the cache, without following a
// link.
func ouvrirLecture(chemin string) (*os.File, error) {
	return agentclient.OuvrirFichier(chemin, os.O_RDONLY, 0)
}
