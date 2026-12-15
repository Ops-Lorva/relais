package screenproxy

import (
	"net/http"
	"testing"
)

// TestProxyAttacks: the hub's session proxy never dials by itself and
// opens no stream on the box for an exotic or local address.
func TestProxyAttacks(t *testing.T) {
	f := newFixture(t)
	s := f.open(7)
	for _, h := range []string{
		"127.0.0.1:80", "127.1:80", "0177.0.0.1:80", "2130706433:80", "0x7f.1:80", "localhost:80", "[::ffff:127.0.0.1]:80",
		"[::ffff:8.8.8.8]:443", "[fe80::1%25eth0]:80", "169.254.169.254:80", "224.0.0.1:80", "255.255.255.255:80", "0.0.0.0:80",
		"[::1]:443", "8.8.8.8:0", "8.8.8.8", "user@8.8.8.8:80", "metadata.google.internal:80",
	} {
		rep, _ := connect(t, f.dial(s.Token()), h)
		if rep.StatusCode == http.StatusOK {
			t.Errorf("CONNECT %s accepted", h)
		}
	}
	if c := f.agents.callList(); len(c) != 0 {
		t.Fatalf("streams opened for refused addresses: %+v", c)
	}
	// Witness: a public address opens one stream, on the session's box and
	// on no other, in its canonical form.
	f.backend("8.8.8.8:443", http.NotFoundHandler())
	rep, _ := connect(t, f.dial(s.Token()), "8.8.8.8:443")
	if rep.StatusCode != http.StatusOK {
		t.Fatalf("witness: %d", rep.StatusCode)
	}
	c := f.agents.callList()
	if len(c) != 1 || c[0].box != 7 || c[0].o.Cible != "8.8.8.8:443" {
		t.Fatalf("streams: %+v", c)
	}
}
