package screenhost

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// socketEntry is a line of /proc/net/tcp or tcp6.
type socketEntry struct {
	local, remote netip.AddrPort
	uid           int
}

var errNoSocket = errors.New("screenhost: peer socket not found")

// PeerUID returns the uid owning the TCP socket at the other end of an
// accepted connection: the socket whose local end is peer and remote end
// is local, read from <procRoot>/net/tcp and tcp6. The relay of a session
// admits its own uid only, so that a session does not borrow the proxy of
// another one.
func PeerUID(procRoot string, peer, local netip.AddrPort) (int, error) {
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	var read bool
	for _, name := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(procRoot, "net", name))
		if err != nil {
			continue
		}
		entries, err := parseProcNet(f)
		f.Close()
		if err != nil {
			return 0, err
		}
		read = true
		for _, e := range entries {
			if e.local == peer && e.remote == local {
				return e.uid, nil
			}
		}
	}
	if !read {
		return 0, fmt.Errorf("screenhost: %s/net/tcp unreadable", procRoot)
	}
	return 0, errNoSocket
}

// parseProcNet reads the table of /proc/net/tcp or tcp6, header included.
func parseProcNet(r io.Reader) ([]socketEntry, error) {
	var entries []socketEntry
	s := bufio.NewScanner(r)
	first := true
	for s.Scan() {
		if first {
			first = false
			continue
		}
		f := strings.Fields(s.Text())
		if len(f) == 0 {
			continue
		}
		if len(f) < 8 {
			return nil, fmt.Errorf("screenhost: short socket line %q", s.Text())
		}
		local, err := parseHexAddrPort(f[1])
		if err != nil {
			return nil, err
		}
		remote, err := parseHexAddrPort(f[2])
		if err != nil {
			return nil, err
		}
		uid, err := strconv.Atoi(f[7])
		if err != nil {
			return nil, fmt.Errorf("screenhost: socket uid %q", f[7])
		}
		entries = append(entries, socketEntry{local: local, remote: remote, uid: uid})
	}
	return entries, s.Err()
}

// parseHexAddrPort reads "0100007F:1F90": the address as 32-bit words in
// the kernel's byte order, the port in hex. Mapped IPv4 is unmapped.
func parseHexAddrPort(s string) (netip.AddrPort, error) {
	a, p, ok := strings.Cut(s, ":")
	raw, err := hex.DecodeString(a)
	if !ok || err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, fmt.Errorf("screenhost: socket address %q", s)
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("screenhost: socket port %q", s)
	}
	b := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.BigEndian.PutUint32(b[i:], binary.NativeEndian.Uint32(raw[i:]))
	}
	addr, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(addr.Unmap(), uint16(port)), nil
}
