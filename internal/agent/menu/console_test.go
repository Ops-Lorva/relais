package menu

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

// terminalFaux est une console : ce qu'on y écrit est gardé, elle rend
// une invite.
type terminalFaux struct {
	mu      sync.Mutex
	ecrit   bytes.Buffer
	breaks  int
	prises  int
	clavier bool
	lu      chan []byte
	ferme   bool
	taille  []string
}

func nouveauTerminalFaux() *terminalFaux {
	t := &terminalFaux{lu: make(chan []byte, 1), clavier: true}
	t.lu <- []byte("\r\nsw-atelier#")
	return t
}

func (t *terminalFaux) Read(b []byte) (int, error) {
	d, ok := <-t.lu
	if !ok {
		return 0, io.EOF
	}
	return copy(b, d), nil
}
func (t *terminalFaux) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ecrit.Write(b)
}
func (t *terminalFaux) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ferme {
		t.ferme = true
		close(t.lu)
	}
	return nil
}
func (t *terminalFaux) Taille(c, l int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.taille = append(t.taille, fmt.Sprintf("%dx%d", c, l))
	return nil
}

func (t *terminalFaux) tailles() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.taille, " ")
}
func (t *terminalFaux) PrendreLaMain() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prises++
	t.clavier = true
	return nil
}
func (t *terminalFaux) RendreLaMain() error { return nil }
func (t *terminalFaux) Clavier() bool       { t.mu.Lock(); defer t.mu.Unlock(); return t.clavier }
func (t *terminalFaux) Break() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.breaks++
	return nil
}

func TestConsoleEchappements(t *testing.T) {
	cas := []struct {
		entree, transmis string
		breaks, prises   int
		sortie           bool
	}{
		{"show ver\r~.", "show ver\r", 0, 0, true},
		{"~.", "", 0, 0, true},
		{"a~.b\r", "a~.b\r", 0, 0, false},
		{"\r~b\r~m\r~~x\r~.", "\r\r\r~x\r", 1, 1, true},
		{"\r~?x", "\r~?x", 0, 0, false},
	}
	for _, c := range cas {
		term := nouveauTerminalFaux()
		e := &echappement{debutLigne: true}
		var transmis bytes.Buffer
		sortie := false
		for _, b := range []byte(c.entree) {
			donnees, action := e.octet(b)
			transmis.Write(donnees)
			switch action {
			case actionSortir:
				sortie = true
			case actionBreak:
				term.Break()
			case actionMain:
				term.PrendreLaMain()
			}
			if sortie {
				break
			}
		}
		if transmis.String() != c.transmis || term.breaks != c.breaks || term.prises != c.prises || sortie != c.sortie {
			t.Errorf("%q : transmis %q, %d break, %d prise, sortie %v", c.entree, transmis.String(), term.breaks, term.prises, sortie)
		}
	}
}

func TestConsoleDansLeMenu(t *testing.T) {
	f := faux()
	term := nouveauTerminalFaux()
	f.OuvrirConsole = func(port string) (local.Terminal, error) {
		if port != "console1" {
			t.Errorf("port %q", port)
		}
		return term, nil
	}
	ecran, _ := essai(t, f, "11show run\rx~b\r~.q")
	if !strings.Contains(ecran, "sw-atelier#") || !strings.Contains(ecran, "~.") {
		t.Fatalf("%s", ecran)
	}
	term.mu.Lock()
	defer term.mu.Unlock()
	if term.ecrit.String() != "show run\rx~b\r" || term.breaks != 0 || !term.ferme {
		// ~b en milieu de ligne n'est pas un échappement.
		t.Fatalf("écrit %q, %d break, fermé %v", term.ecrit.String(), term.breaks, term.ferme)
	}
}
