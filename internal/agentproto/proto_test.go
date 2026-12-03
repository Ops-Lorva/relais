package agentproto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestTrameAllerRetour(t *testing.T) {
	b := EncoderTrame(7, []byte("show ver\r"))
	canal, p, err := DecoderTrame(b)
	if err != nil {
		t.Fatal(err)
	}
	if canal != 7 || !bytes.Equal(p, []byte("show ver\r")) {
		t.Fatalf("canal=%d charge=%q", canal, p)
	}
}

func TestTrameTropCourte(t *testing.T) {
	if _, _, err := DecoderTrame([]byte{0, 0, 7}); err == nil {
		t.Fatal("erreur attendue pour une trame de 3 octets")
	}
}

func TestMessageAllerRetour(t *testing.T) {
	o := OuvrirFlux{Canal: 3, Type: "console", Port: "console1", Cols: 120, Lignes: 32}
	m, err := Nouveau(TFluxOuvrir, o)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, attendu := range []string{`"type":"flux.ouvrir"`, `"port":"console1"`} {
		if !strings.Contains(s, attendu) {
			t.Fatalf("%s absent de %s", attendu, s)
		}
	}
	var m2 Message
	if err := json.Unmarshal(b, &m2); err != nil {
		t.Fatal(err)
	}
	if m2.Type != TFluxOuvrir {
		t.Fatalf("type %q", m2.Type)
	}
	var o2 OuvrirFlux
	if err := m2.Lire(&o2); err != nil {
		t.Fatal(err)
	}
	if o2 != o {
		t.Fatalf("relu %+v, attendu %+v", o2, o)
	}
}

func TestNormaliserCode(t *testing.T) {
	if got := NormaliserCode(" k7q4-9mzt "); got != "K7Q49MZT" {
		t.Fatalf("got %q", got)
	}
}
