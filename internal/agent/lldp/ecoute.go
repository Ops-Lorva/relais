package lldp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Ecoute keeps the announced neighbours, each for the duration of its
// announcement.
type Ecoute struct {
	mu         sync.Mutex
	voisins    map[string]vu
	maintenant func() time.Time
}

type vu struct {
	v      agentproto.Voisin
	expire time.Time
}

// NouvelleEcoute returns a listener without neighbours.
func NouvelleEcoute() *Ecoute {
	return &Ecoute{voisins: map[string]vu{}, maintenant: time.Now}
}

// Recevoir takes a frame into account; an unreadable frame is ignored.
func (e *Ecoute) Recevoir(trame []byte) {
	a, err := Lire(trame)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.Duree <= 0 {
		delete(e.voisins, a.Cle) // the neighbour announces its departure
		return
	}
	n := e.maintenant()
	a.Voisin.Vu = n.Unix()
	e.voisins[a.Cle] = vu{v: a.Voisin, expire: n.Add(a.Duree)}
}

// Voisins returns the neighbours whose announcement is still running,
// CDP first then by name and port.
func (e *Ecoute) Voisins() []agentproto.Voisin {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := e.maintenant()
	l := make([]agentproto.Voisin, 0, len(e.voisins))
	for cle, x := range e.voisins {
		if !n.Before(x.expire) {
			delete(e.voisins, cle)
			continue
		}
		l = append(l, x.v)
	}
	sort.Slice(l, func(i, j int) bool {
		a, b := l[i], l[j]
		if a.Protocole != b.Protocole {
			return a.Protocole < b.Protocole
		}
		if a.Nom != b.Nom {
			return a.Nom < b.Nom
		}
		return a.Port < b.Port
	})
	return l
}

// filtre is the BPF filter set on the socket: LLDP ethertype, or
// destination 01:00:0c:cc:cc:cc (CDP).
var filtre = []unix.SockFilter{
	{Code: 0x28, K: 12},                       // ldh [12]
	{Code: 0x15, Jt: 4, Jf: 0, K: typeLLDP},   // jeq #0x88cc → accept
	{Code: 0x20, K: 0},                        // ld [0]
	{Code: 0x15, Jt: 0, Jf: 3, K: 0x01000ccc}, // jeq #0x01000ccc, otherwise reject
	{Code: 0x28, K: 4},                        // ldh [4]
	{Code: 0x15, Jt: 0, Jf: 1, K: 0xcccc},     // jeq #0xcccc, otherwise reject
	{Code: 0x06, K: 0x40000},                  // accept
	{Code: 0x06, K: 0},                        // reject
}

// Multicast addresses to receive: LLDP (nearest bridge) and CDP.
var multicasts = [][6]byte{{0x01, 0x80, 0xc2, 0x00, 0x00, 0x0e}, macCDP}

// Ecouter reads the announcements received on the interface until the
// end of ctx. Read-only AF_PACKET socket (CAP_NET_RAW): nothing is sent.
func (e *Ecoute) Ecouter(ctx context.Context, nom string) error {
	iface, err := net.InterfaceByName(nom)
	if err != nil {
		return err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_ALL)))
	if err != nil {
		return fmt.Errorf("lldp : socket : %w", err)
	}
	defer unix.Close(fd)
	prog := unix.SockFprog{Len: uint16(len(filtre)), Filter: &filtre[0]}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &prog); err != nil {
		return fmt.Errorf("lldp : filtre : %w", err)
	}
	for _, m := range multicasts {
		mr := unix.PacketMreq{Ifindex: int32(iface.Index), Type: unix.PACKET_MR_MULTICAST, Alen: 6}
		copy(mr.Address[:], m[:])
		if err := unix.SetsockoptPacketMreq(fd, unix.SOL_PACKET, unix.PACKET_ADD_MEMBERSHIP, &mr); err != nil {
			return fmt.Errorf("lldp : multicast : %w", err)
		}
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ALL), Ifindex: iface.Index}); err != nil {
		return fmt.Errorf("lldp : bind : %w", err)
	}
	// Regular wake-up to notice the end of ctx.
	tv := unix.Timeval{Sec: 1}
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		return err
	}
	buf := make([]byte, 9216)
	for ctx.Err() == nil {
		n, de, err := unix.Recvfrom(fd, buf, 0)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("lldp : lecture : %w", err)
		}
		if ll, ok := de.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
			continue
		}
		e.Recevoir(buf[:n])
	}
	return nil
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }
