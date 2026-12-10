package menu

import (
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Recognised keys.
const (
	toucheInconnue = iota
	toucheCaractere
	toucheHaut
	toucheBas
	toucheGauche
	toucheDroite
	toucheEntree
	toucheEffacer
	toucheAnnuler // Ctrl-C, Esc
	toucheFin     // Ctrl-D, end of input
	toucheTaille  // terminal resized (SIGWINCH): redraw
)

// Touche is a key read from the keyboard.
type Touche struct {
	Code int
	Rune rune // toucheCaractere
}

// morceau is the result of a read of the input.
type morceau struct {
	b   []byte
	err error
}

// lecteur reads the input on demand: never more than one read in
// progress, and none when nobody is waiting. A shell started from the
// menu therefore reads the terminal alone.
type lecteur struct {
	demandes  chan struct{}
	morceaux  chan morceau
	enAttente bool
	reste     []byte
	fin       bool
	// redim signals a resized terminal; nil without a signal.
	redim <-chan os.Signal
}

func nouveauLecteur(r io.Reader) *lecteur {
	l := &lecteur{demandes: make(chan struct{}), morceaux: make(chan morceau)}
	go func() {
		buf := make([]byte, 4096)
		for range l.demandes {
			n, err := r.Read(buf)
			l.morceaux <- morceau{append([]byte(nil), buf[:n]...), err}
		}
	}()
	return l
}

// demander starts a read if none is in progress and returns the channel
// where it will arrive; pass the result to recevoir.
func (l *lecteur) demander() <-chan morceau {
	if !l.enAttente && !l.fin {
		l.enAttente = true
		l.demandes <- struct{}{}
	}
	return l.morceaux
}

func (l *lecteur) recevoir(m morceau) {
	l.enAttente = false
	l.reste = append(l.reste, m.b...)
	if m.err != nil {
		l.fin = true
	}
}

// octets returns what is already read, otherwise waits for a read; nil at
// the end.
func (l *lecteur) octets() []byte {
	for len(l.reste) == 0 && !l.fin {
		l.recevoir(<-l.demander())
	}
	b := l.reste
	l.reste = nil
	return b
}

// rendre puts unconsumed bytes back in front of the input.
func (l *lecteur) rendre(b []byte) {
	l.reste = append(append([]byte(nil), b...), l.reste...)
}

// disponible returns a key already read, without waiting.
func (l *lecteur) disponible() (Touche, bool) {
	for len(l.reste) > 0 {
		t, n := decoder(l.reste, l.fin)
		if n == 0 {
			return Touche{}, false
		}
		l.reste = l.reste[n:]
		if t.Code != toucheInconnue {
			return t, true
		}
	}
	if l.fin {
		return Touche{Code: toucheFin}, true
	}
	return Touche{}, false
}

// touche waits for the next key; toucheTaille if the terminal changes
// size in the meantime.
func (l *lecteur) touche() Touche {
	for {
		if t, ok := l.disponible(); ok {
			return t
		}
		// Start of a sequence with nothing after (Esc alone): Annuler after a
		// short delay rather than at the next key.
		var delai <-chan time.Time
		if len(l.reste) > 0 && l.reste[0] == 0x1b {
			delai = time.After(delaiEchap)
		}
		select {
		case x := <-l.demander():
			l.recevoir(x)
		case <-l.redim:
			return Touche{Code: toucheTaille}
		case <-delai:
			l.reste = nil // the whole incomplete sequence
			return Touche{Code: toucheAnnuler}
		}
	}
}

// delaiEchap separates Esc alone from the start of a sequence (arrow).
const delaiEchap = 100 * time.Millisecond

// decoder reads a key at the start of b; n = 0 if more bytes are needed.
func decoder(b []byte, fin bool) (Touche, int) {
	if len(b) == 0 {
		return Touche{}, 0
	}
	switch c := b[0]; {
	case c == 0x1b:
		if len(b) == 1 || ((b[1] == '[' || b[1] == 'O') && len(b) == 2) {
			if fin {
				return Touche{Code: toucheAnnuler}, len(b)
			}
			return Touche{}, 0
		}
		if b[1] != '[' && b[1] != 'O' {
			return Touche{Code: toucheAnnuler}, 1
		}
		switch b[2] {
		case 'A':
			return Touche{Code: toucheHaut}, 3
		case 'B':
			return Touche{Code: toucheBas}, 3
		case 'C':
			return Touche{Code: toucheDroite}, 3
		case 'D':
			return Touche{Code: toucheGauche}, 3
		}
		// Other sequence: ignored up to its final byte.
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return Touche{}, i + 1
			}
		}
		if fin {
			return Touche{}, len(b)
		}
		return Touche{}, 0
	case c == '\r' || c == '\n':
		return Touche{Code: toucheEntree}, 1
	case c == 0x7f || c == 0x08:
		return Touche{Code: toucheEffacer}, 1
	case c == 0x03:
		return Touche{Code: toucheAnnuler}, 1
	case c == 0x04:
		return Touche{Code: toucheFin}, 1
	case c < 0x20:
		return Touche{}, 1
	}
	if !utf8.FullRune(b) && !fin {
		return Touche{}, 0
	}
	r, n := utf8.DecodeRune(b)
	if r == utf8.RuneError {
		return Touche{}, n
	}
	return Touche{Code: toucheCaractere, Rune: r}, n
}

// ANSI sequences used.
const (
	ansiEffacer     = "\x1b[H\x1b[2J"
	ansiInverse     = "\x1b[7m"
	ansiGras        = "\x1b[1m"
	ansiNormal      = "\x1b[0m"
	ansiLigne       = "\r\x1b[K"
	ansiEcranMenu   = "\x1b[?1049h" // alternate screen: the terminal is given back intact
	ansiEcranNormal = "\x1b[?1049l"
)

// ecran writes to the terminal, in raw mode: each line ending is \r\n;
// outside a UTF-8 locale, the symbols switch to ASCII.
type ecran struct {
	w  io.Writer
	st style
}

func (e *ecran) ecrire(s string) { io.WriteString(e.w, e.st.texte(s)) }

func (e *ecran) ligne(s string) {
	e.ecrire(strings.ReplaceAll(s, "\n", "\r\n") + "\r\n")
}

// Minimum sizes of the menu; below them, the shell.
const (
	colonnesMin = 40
	lignesMin   = 12
)

// tailleTerminal returns the terminal's size; error if fd is not one.
func tailleTerminal(fd int) (cols, lignes int, err error) {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0, err
	}
	return int(ws.Col), int(ws.Row), nil
}

// modeBrut switches the terminal to raw mode (key by key, without echo or
// signals) and returns what restores it.
func modeBrut(fd int) (func(), error) {
	avant, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	t := *avant
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8
	t.Cc[unix.VMIN] = 1
	t.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &t); err != nil {
		return nil, err
	}
	return func() { unix.IoctlSetTermios(fd, unix.TCSETS, avant) }, nil
}
