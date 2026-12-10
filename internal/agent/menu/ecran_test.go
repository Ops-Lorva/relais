package menu

import (
	"bufio"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

func TestDecoderTouches(t *testing.T) {
	l := nouveauLecteur(strings.NewReader("\x1b[A\x1b[B3q\r\x7fé\x03\x1bOB"))
	attendu := []Touche{
		{Code: toucheHaut}, {Code: toucheBas}, {Code: toucheCaractere, Rune: '3'}, {Code: toucheCaractere, Rune: 'q'},
		{Code: toucheEntree}, {Code: toucheEffacer}, {Code: toucheCaractere, Rune: 'é'}, {Code: toucheAnnuler}, {Code: toucheBas},
		{Code: toucheFin},
	}
	for i, a := range attendu {
		if got := l.touche(); got != a {
			t.Fatalf("touche %d : %+v, attendu %+v", i, got, a)
		}
	}
}

// ouvrirPTY returns the master and the slave of a pseudo-terminal.
func ouvrirPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("pas de pseudo-terminal : %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	maitre := os.NewFile(uintptr(fd), "ptmx")
	esclave, err := os.OpenFile("/dev/pts/"+itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { maitre.Close(); esclave.Close() })
	return maitre, esclave
}

func itoa(n int) string {
	b := []byte{}
	for {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
		if n == 0 {
			return string(b)
		}
	}
}

func TestMenuSurPseudoTerminal(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	if err := unix.IoctlSetWinsize(int(esclave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 100, Row: 30}); err != nil {
		t.Fatal(err)
	}
	l := &lancements{}
	fini := make(chan error, 1)
	go func() {
		_, err := Principal(Environnement{
			Entree: esclave, Sortie: esclave,
			Env:     func(c string) string { return map[string]string{"LANG": "es_ES.UTF-8"}[c] },
			Service: func() (local.Service, error) { return faux(), nil },
			Lancer:  l.lancer,
		})
		fini <- err
	}()
	// The screen arrives, in Spanish; a key without Enter is enough (raw
	// mode).
	lire := bufio.NewReader(maitre)
	attendre := func(s string) {
		t.Helper()
		var vu strings.Builder
		delai := time.Now().Add(10 * time.Second)
		maitre.SetReadDeadline(delai)
		for !strings.Contains(vu.String(), s) {
			b := make([]byte, 512)
			n, err := lire.Read(b)
			vu.Write(b[:n])
			if err != nil {
				t.Fatalf("%q non vu : %v\n%s", s, err, vu.String())
			}
		}
	}
	attendre("q salir")
	io.WriteString(maitre, "q")
	select {
	case err := <-fini:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("le menu ne rend pas la main")
	}
	// The terminal gets its previous mode back.
	tio, err := unix.IoctlGetTermios(int(esclave.Fd()), unix.TCGETS)
	if err != nil || tio.Lflag&unix.ICANON == 0 || tio.Lflag&unix.ECHO == 0 {
		t.Fatalf("mode brut laissé : %v", err)
	}
}

func TestEcranTropPetit(t *testing.T) {
	_, esclave := ouvrirPTY(t)
	if err := unix.IoctlSetWinsize(int(esclave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 30, Row: 8}); err != nil {
		t.Fatal(err)
	}
	l := &lancements{}
	_, err := Principal(Environnement{
		Entree: esclave, Sortie: io.Discard,
		Env:     func(string) string { return "" },
		Service: func() (local.Service, error) { return faux(), nil },
		Lancer:  l.lancer,
	})
	if err != nil || len(l.appels) != 1 || l.appels[0][0] != "/bin/bash" {
		t.Fatalf("%v %v", err, l.appels)
	}
}

// TestEchapSeul: Esc alone, with nothing after, means Annuler without
// waiting for the next key.
func TestEchapSeul(t *testing.T) {
	lecture, ecriture := io.Pipe()
	defer ecriture.Close()
	l := nouveauLecteur(lecture)
	go io.WriteString(ecriture, "\x1b")
	fini := make(chan Touche)
	go func() { fini <- l.touche() }()
	select {
	case got := <-fini:
		if got.Code != toucheAnnuler {
			t.Fatalf("%+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Échap seul attend une autre touche")
	}
	// An arrow arriving in one block stays an arrow.
	go io.WriteString(ecriture, "\x1b[A")
	if got := l.touche(); got.Code != toucheHaut {
		t.Fatalf("%+v", got)
	}
}
