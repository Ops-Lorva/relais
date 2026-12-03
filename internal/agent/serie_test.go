package agent

import (
	"io"
	"reflect"
	"testing"
	"time"
)

func lireAuMoins(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	buf := make([]byte, 0, n)
	tmp := make([]byte, 64)
	for len(buf) < n {
		k, err := r.Read(tmp)
		if err != nil {
			t.Fatalf("lecture : %v (déjà lu %q)", err, buf)
		}
		buf = append(buf, tmp[:k]...)
	}
	return string(buf)
}

func TestSerieEchange(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Write([]byte("show ver\r")); err != nil {
		t.Fatal(err)
	}
	maitre.SetReadDeadline(time.Now().Add(echeance(t)))
	if got := lireAuMoins(t, maitre, 9); got != "show ver\r" {
		t.Fatalf("maître a lu %q", got)
	}
	if _, err := maitre.Write([]byte("SW#")); err != nil {
		t.Fatal(err)
	}
	s.SetReadDeadline(time.Now().Add(echeance(t)))
	if got := lireAuMoins(t, s, 3); got != "SW#" {
		t.Fatalf("agent a lu %q", got)
	}
	if err := s.Taille(132, 40); err != nil {
		t.Fatal(err)
	}
	if err := s.Break(); err != nil {
		t.Fatal(err)
	}
}

func TestSerieVitesseInconnue(t *testing.T) {
	_, esclave := ouvrirPTY(t)
	if _, err := OuvrirSerie(esclave, 12345); err == nil {
		t.Fatal("vitesse 12345 acceptée")
	}
}

func TestSondeRepond(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		buf := make([]byte, 16)
		maitre.SetReadDeadline(time.Now().Add(echeance(t)))
		if n, err := maitre.Read(buf); err == nil && n > 0 {
			maitre.Write([]byte("\r\nSW#"))
		}
	}()
	if !Sonder(s, echeance(t)) {
		t.Fatal("équipement muet")
	}
}

func TestSondeMuet(t *testing.T) {
	_, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	debut := time.Now()
	if Sonder(s, 300*time.Millisecond) {
		t.Fatal("réponse inventée")
	}
	if d := time.Since(debut); d > time.Second {
		t.Fatalf("sonde trop longue : %v", d)
	}
	// La sonde ne laisse pas d'échéance derrière elle.
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
}

// consoleFactice répond à un retour chariot comme un équipement réglé à
// vitesse : texte lisible à la bonne vitesse, octets incohérents sinon.
type consoleFactice struct {
	vitesse, ouverte int
	ecrit            bool
	reponse          []byte
}

func (c *consoleFactice) Write(b []byte) (int, error) {
	c.ecrit = true
	if c.ouverte == c.vitesse {
		c.reponse = []byte("\r\nsw-atelier>")
	} else {
		c.reponse = []byte{0x00, 0xf8, 0x80, 0xfe, 0x00, 0x9c}
	}
	return len(b), nil
}

func (c *consoleFactice) Read(b []byte) (int, error) {
	if !c.ecrit || len(c.reponse) == 0 {
		return 0, io.EOF
	}
	n := copy(b, c.reponse)
	c.reponse = c.reponse[n:]
	return n, nil
}

func (c *consoleFactice) Close() error { return nil }

func essaisVitesse(t *testing.T, vitesse int) (func(int) (io.ReadWriteCloser, error), *[]int) {
	t.Helper()
	var essais []int
	return func(v int) (io.ReadWriteCloser, error) {
		essais = append(essais, v)
		return &consoleFactice{vitesse: vitesse, ouverte: v}, nil
	}, &essais
}

func TestVitesseTrouvee(t *testing.T) {
	ouvrir, essais := essaisVitesse(t, 115200)
	v, ok := TrouverVitesse(ouvrir, func() bool { return true }, 0)
	if !ok || v != 115200 || !reflect.DeepEqual(*essais, []int{9600, 115200}) {
		t.Fatalf("%d %v %v", v, ok, *essais)
	}
	ouvrir, essais = essaisVitesse(t, 57600)
	if v, ok := TrouverVitesse(ouvrir, func() bool { return true }, 0); !ok || v != 57600 ||
		!reflect.DeepEqual(*essais, []int{9600, 115200, 19200, 38400, 57600}) {
		t.Fatalf("%d %v %v", v, ok, *essais)
	}
	// Muet ou incohérent partout : rien de trouvé.
	ouvrir, _ = essaisVitesse(t, 4800)
	if v, ok := TrouverVitesse(ouvrir, func() bool { return true }, 0); ok {
		t.Fatalf("vitesse inventée : %d", v)
	}
}

func TestVitesseTrouveeSurPTY(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	go func() {
		buf := make([]byte, 16)
		maitre.SetReadDeadline(time.Now().Add(echeance(t)))
		if n, err := maitre.Read(buf); err == nil && n > 0 {
			maitre.Write([]byte("\r\nSW#"))
		}
	}()
	ouvrir := func(v int) (io.ReadWriteCloser, error) { return OuvrirSerie(esclave, v) }
	if v, ok := TrouverVitesse(ouvrir, func() bool { return true }, 0); !ok || v != 9600 {
		t.Fatalf("%d %v", v, ok)
	}
}

func TestPasDEssaiEnSession(t *testing.T) {
	ouvrir, essais := essaisVitesse(t, 115200)
	if _, ok := TrouverVitesse(ouvrir, func() bool { return false }, 0); ok || len(*essais) != 0 {
		t.Fatalf("essai pendant une session : %v", *essais)
	}
	// Une session qui s'ouvre pendant les essais les arrête.
	ouvrir, essais = essaisVitesse(t, 57600)
	appels := 0
	libre := func() bool { appels++; return appels <= 2 }
	if _, ok := TrouverVitesse(ouvrir, libre, 0); ok || len(*essais) != 2 {
		t.Fatalf("essais poursuivis : %v", *essais)
	}
}

func TestImprimable(t *testing.T) {
	for s, attendu := range map[string]bool{
		"\r\nSW#": true, "Username: ": true, "\r\n": false, "": false,
		"\x00\xf8\x80": false, "\xfe\xfeab\xff\xff\x80": false,
	} {
		if Imprimable([]byte(s)) != attendu {
			t.Errorf("%q", s)
		}
	}
}
