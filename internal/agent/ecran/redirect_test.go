package ecran

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

// TestRedirectToRefusedAddress: a page at a reachable address redirects to
// loopback, link-local or a refused network (the tunnel's); the browser,
// here an http.Client following redirects through the filter, never reads
// the internal target.
func TestRedirectToRefusedAddress(t *testing.T) {
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "INTERNAL-SECRET") }))
	defer secret.Close() // 127.0.0.1:port
	sport := secret.URL[strings.LastIndex(secret.URL, ":")+1:]
	// The origin: an address of the test machine other than loopback.
	var ip string
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		if p, ok := a.(*net.IPNet); ok && p.IP.To4() != nil && !p.IP.IsLoopback() {
			ip = p.IP.String()
			break
		}
	}
	if ip == "" {
		t.Skip("no address other than loopback")
	}
	l, err := net.Listen("tcp", ip+":0")
	if err != nil {
		t.Skip(err)
	}
	var cible string
	origine := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			io.WriteString(w, "PAGE-OK")
			return
		}
		http.Redirect(w, r, cible, http.StatusFound)
	})}}
	origine.Start()
	defer origine.Close()

	f, err := EcouterFiltre([]netip.Prefix{netip.MustParsePrefix("10.200.0.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mandataire, _ := url.Parse("http://" + f.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mandataire)}}

	rep, err := client.Get("http://" + l.Addr().String() + "/ok")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rep.Body)
	rep.Body.Close()
	if string(b) != "PAGE-OK" {
		t.Fatalf("witness: %d %q", rep.StatusCode, b)
	}
	for _, c := range []string{
		secret.URL + "/", "http://localhost:" + sport + "/", "http://127.1:" + sport + "/", "http://2130706433:" + sport + "/",
		"http://169.254.169.254/latest/", "http://[::1]:1/", "http://10.200.0.1/", "http://10.200.0.7:22/", "ftp://8.8.8.8/",
	} {
		cible = c
		rep, err := client.Get("http://" + l.Addr().String() + "/go")
		if err != nil {
			// ftp://: the client refuses the scheme, nothing goes out.
			continue
		}
		b, _ := io.ReadAll(rep.Body)
		rep.Body.Close()
		if strings.Contains(string(b), "INTERNAL-SECRET") || rep.StatusCode != http.StatusForbidden {
			t.Errorf("redirect to %s: %d %q", c, rep.StatusCode, b)
		}
	}
}
