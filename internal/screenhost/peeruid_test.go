package screenhost

import (
	"net/netip"
	"strings"
	"testing"
)

func TestPeerUIDFromProcNet(t *testing.T) {
	ap := netip.MustParseAddrPort
	for _, c := range []struct {
		peer, local string
		uid         int
	}{
		{"127.0.0.1:50000", "127.0.0.1:41394", 20001},
		{"127.0.0.1:50001", "127.0.0.1:41394", 20002},
		{"[::1]:50010", "[::1]:8080", 20003},
		{"127.0.0.1:50020", "127.0.0.1:41394", 20004},          // v4-mapped in tcp6
		{"[::ffff:127.0.0.1]:50000", "127.0.0.1:41394", 20001}, // mapped peer, plain entry
	} {
		uid, err := PeerUID("testdata/proc", ap(c.peer), ap(c.local))
		if err != nil || uid != c.uid {
			t.Errorf("%s -> %s: %d, %v; want %d", c.peer, c.local, uid, err, c.uid)
		}
	}
	// The accepted side (owned by root) is never taken for the peer.
	if uid, err := PeerUID("testdata/proc", ap("127.0.0.1:41394"), ap("127.0.0.1:50002")); err == nil {
		t.Errorf("unknown socket: uid %d", uid)
	}
	if _, err := PeerUID("testdata/missing", ap("127.0.0.1:50000"), ap("127.0.0.1:41394")); err == nil {
		t.Error("missing /proc accepted")
	}
}

func TestParseProcNetRejectsGarbage(t *testing.T) {
	for _, s := range []string{
		"header\n   0: 0100007F 0100007F:A1B2 01 0 0 0 20001 0 1\n",
		"header\n   0: 0100007F:ZZZZ 0100007F:A1B2 01 0 0 0 20001 0 1\n",
		"header\n   0: 01007F:A1B2 0100007F:A1B2 01 0 0 0 20001 0 1\n",
		"header\n   0: 0100007F:A1B2 0100007F:A1B2 01 0 0 0 x 0 1\n",
		"header\n   0: 0100007F:A1B2\n",
	} {
		if _, err := parseProcNet(strings.NewReader(s)); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
