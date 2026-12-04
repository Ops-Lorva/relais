package aide

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// TestTelnetOptions : seules echo et suppress-go-ahead sont acceptées ;
// toute autre option est refusée, les sous-négociations ignorées, IAC
// doublé dans les deux sens.
func TestTelnetOptions(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	tc := nouveauTelnet(a)
	go func() {
		b.Write([]byte{
			iac, will, optEcho, iac, will, optSGA, iac, do, 24, iac, do, 31, iac, will, 200, iac, do, optSGA,
			'a', iac, iac, 'b', iac, sb, 24, 1, iac, se, iac, nop, 'c', '\r', 0, 'd',
		})
		// Une option déjà acceptée n'est pas réacquittée.
		b.Write([]byte{iac, will, optEcho, 'e'})
	}()
	var recu []byte
	buf := make([]byte, 64)
	for len(recu) < 7 {
		n, err := tc.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		recu = append(recu, buf[:n]...)
	}
	if want := []byte{'a', 0xff, 'b', 'c', '\r', 'd', 'e'}; !bytes.Equal(recu, want) {
		t.Fatalf("données %q, %q attendu", recu, want)
	}
	go tc.Write([]byte{'x', 0xff, 'y'})
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	want := []byte{
		iac, do, optEcho, iac, do, optSGA, iac, wont, 24, iac, wont, 31, iac, dont, 200, iac, will, optSGA,
		'x', iac, iac, 'y',
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatalf("%q : %v", got, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("réponses\n%v\n%v attendu", got, want)
	}
}

// TestTelnetSession : login puis commande à travers un serveur telnet
// qui négocie d'abord ses options.
func TestTelnetSession(t *testing.T) {
	f := &fauxEquipement{login: true, utilisateur: "admin", mdp: "mdp", enable: "en"}
	adresse := fauxTelnet(t, f)
	s, err := ouvrirTelnet(adresse, time.Second*5)
	if err != nil {
		t.Fatal(err)
	}
	defer s.fermer()
	if err := s.login(map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "en"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

// fauxTelnet sert f en telnet sur 127.0.0.1 : WILL ECHO, WILL SGA, DO
// TTYPE, puis l'équipement (les réponses du client sont lues et
// ignorées).
func fauxTelnet(t *testing.T, f *fauxEquipement) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.Write([]byte{iac, will, optEcho, iac, will, optSGA, iac, do, 24})
				f.servir(&serveurTelnet{c: c})
			}()
		}
	}()
	return ln.Addr().String()
}

// serveurTelnet retire les commandes IAC reçues par le faux serveur.
type serveurTelnet struct {
	c   net.Conn
	iac int
}

func (s *serveurTelnet) Write(b []byte) (int, error) { return s.c.Write(b) }
func (s *serveurTelnet) Read(b []byte) (int, error) {
	for {
		buf := make([]byte, len(b))
		n, err := s.c.Read(buf)
		k := 0
		for _, c := range buf[:n] {
			switch {
			case s.iac > 0:
				s.iac--
			case c == iac:
				s.iac = 2
			default:
				b[k] = c
				k++
			}
		}
		if k > 0 || err != nil {
			return k, err
		}
	}
}
