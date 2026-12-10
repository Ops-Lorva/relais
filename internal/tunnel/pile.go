package tunnel

// The tunnel's network stack: a wireguard-go tun interface served by
// gVisor, in process. It follows wireguard-go's tun/netstack (MIT),
// reduced to IPv4 and TCP listening, with in addition the hot adding and
// removing of addresses: during a renumbering, the hub carries the .1
// address of both networks.

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

const (
	nic = 1
	mtu = 1420
)

// pile is the hub's tun interface; it implements tun.Device.
type pile struct {
	ep       *channel.Endpoint
	stack    *stack.Stack
	notif    *channel.NotificationHandle
	events   chan tun.Event
	entrants chan *buffer.View
	ferme    sync.Once
}

var _ tun.Device = (*pile)(nil)

// nouvellePile returns an IPv4 stack without an address.
func nouvellePile() (*pile, error) {
	p := &pile{
		ep: channel.New(1024, mtu, ""),
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, icmp.NewProtocol4},
			HandleLocal:        true,
		}),
		events:   make(chan tun.Event, 10),
		entrants: make(chan *buffer.View),
	}
	sack := tcpip.TCPSACKEnabled(true)
	if err := p.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil {
		return nil, fmt.Errorf("pile: SACK : %v", err)
	}
	p.notif = p.ep.AddNotify(p)
	if err := p.stack.CreateNIC(nic, p.ep); err != nil {
		return nil, fmt.Errorf("pile: interface : %v", err)
	}
	p.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: nic})
	p.events <- tun.EventUp
	return p, nil
}

// ajouterAdresse gives address a to the stack; no effect if it has it.
func (p *pile) ajouterAdresse(a netip.Addr) error {
	pa := tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFromSlice(a.AsSlice()).WithPrefix(),
	}
	if err := p.stack.AddProtocolAddress(nic, pa, stack.AddressProperties{}); err != nil {
		if _, ok := err.(*tcpip.ErrDuplicateAddress); ok {
			return nil
		}
		return fmt.Errorf("pile: adresse %s : %v", a, err)
	}
	return nil
}

// retirerAdresse removes address a from the stack; no effect if it does not have it.
func (p *pile) retirerAdresse(a netip.Addr) {
	p.stack.RemoveAddress(nic, tcpip.AddrFromSlice(a.AsSlice()))
}

// ecouter opens a TCP listener on the port, for all the stack's addresses.
func (p *pile) ecouter(port uint16) (net.Listener, error) {
	return gonet.ListenTCP(p.stack, tcpip.FullAddress{NIC: nic, Port: port}, ipv4.ProtocolNumber)
}

func (p *pile) File() *os.File           { return nil }
func (p *pile) MTU() (int, error)        { return mtu, nil }
func (p *pile) Name() (string, error)    { return "relais", nil }
func (p *pile) Events() <-chan tun.Event { return p.events }
func (p *pile) BatchSize() int           { return 1 }

// Read returns to the WireGuard device a packet emitted by the stack.
func (p *pile) Read(bufs [][]byte, tailles []int, decalage int) (int, error) {
	v, ok := <-p.entrants
	if !ok {
		return 0, os.ErrClosed
	}
	n, err := v.Read(bufs[0][decalage:])
	if err != nil {
		return 0, err
	}
	tailles[0] = n
	return 1, nil
}

// Write injects into the stack the packets received from the tunnel.
func (p *pile) Write(bufs [][]byte, decalage int) (int, error) {
	for _, b := range bufs {
		paquet := b[decalage:]
		if len(paquet) == 0 {
			continue
		}
		if paquet[0]>>4 != 4 {
			return 0, syscall.EAFNOSUPPORT
		}
		pkb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(paquet)})
		p.ep.InjectInbound(header.IPv4ProtocolNumber, pkb)
	}
	return len(bufs), nil
}

// WriteNotify is called by the endpoint when the stack emits a packet.
func (p *pile) WriteNotify() {
	pkt := p.ep.Read()
	if pkt == nil {
		return
	}
	v := pkt.ToView()
	pkt.DecRef()
	p.entrants <- v
}

func (p *pile) Close() error {
	p.ferme.Do(func() {
		p.stack.RemoveNIC(nic)
		p.stack.Close()
		p.ep.RemoveNotify(p.notif)
		p.ep.Close()
		close(p.events)
		close(p.entrants)
	})
	return nil
}
