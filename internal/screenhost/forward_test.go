package screenhost

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// fakeProxy stands for the hub's proxy.sock: it reports each token line,
// then echoes.
func fakeProxy(t *testing.T) (string, chan string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proxy.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	tokens := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				tok, err := screenproto.ReadTokenLine(r)
				if err != nil {
					return
				}
				tokens <- tok
				io.Copy(c, r)
			}()
		}
	}()
	return path, tokens
}

func TestRelayPrefixesTokenForSessionUID(t *testing.T) {
	proxy, tokens := fakeProxy(t)
	tok, _ := screenproto.NewToken()
	r, err := listenRelay(tok, proxy, "/proc", os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := net.Dial("tcp", r.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "CONNECT 10.0.0.1:443 HTTP/1.1\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got := <-tokens; got != tok {
		t.Fatalf("token %q", got)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "CONNECT 10.0.0.1:443 HTTP/1.1\r\n" {
		t.Fatalf("%q %v", line, err)
	}
}

func TestRelayRefusesForeignUID(t *testing.T) {
	proxy, tokens := fakeProxy(t)
	tok, _ := screenproto.NewToken()
	r, err := listenRelay(tok, proxy, "/proc", os.Getuid()+1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := net.Dial("tcp", r.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "CONNECT 10.0.0.1:443 HTTP/1.1\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 8)); err == nil || n > 0 {
		t.Fatalf("foreign uid served: %d %v", n, err)
	}
	select {
	case got := <-tokens:
		t.Fatalf("proxy reached with %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRelayCloseCutsConnections(t *testing.T) {
	proxy, tokens := fakeProxy(t)
	tok, _ := screenproto.NewToken()
	r, err := listenRelay(tok, proxy, "/proc", os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", r.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	<-tokens
	r.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 8)); err == nil || os.IsTimeout(err) {
		t.Fatalf("connection survived: %v", err)
	}
	if _, err := net.DialTimeout("tcp", r.Addr(), time.Second); err == nil {
		t.Fatal("relay still listening")
	}
}
