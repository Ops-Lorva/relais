package menu

import (
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Touches reconnues.
const (
	toucheInconnue = iota
	toucheCaractere
	toucheHaut
	toucheBas
	toucheGauche
	toucheDroite
	toucheEntree
	toucheEffacer
	toucheAnnuler // Ctrl-C, Échap
	toucheFin     // Ctrl-D, fin de l'entrée
	toucheTaille  // terminal redimensionné (SIGWINCH) : redessiner
)

// Touche est une touche lue au clavier.
type Touche struct {
	Code int
	Rune rune // toucheCaractere
}

// morceau est le résultat d'une lecture de l'entrée.
type morceau struct {
	b   []byte
	err error
}

// lecteur lit l'entrée à la demande : jamais plus d'une lecture en cours,
// et aucune quand personne n'attend. Un shell lancé depuis le menu lit
// donc seul le terminal.
type lecteur struct {
	demandes  chan struct{}
	morceaux  chan morceau
	enAttente bool
	reste     []byte
	fin       bool
	// redim signale un terminal redimensionné ; nil sans signal.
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

// demander lance une lecture s'il n'y en a pas en cours et rend le canal
// où elle arrivera ; passer le résultat à recevoir.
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

// octets rend ce qui est déjà lu, sinon attend une lecture ; nil à la fin.
func (l *lecteur) octets() []byte {
	for len(l.reste) == 0 && !l.fin {
		l.recevoir(<-l.demander())
	}
	b := l.reste
	l.reste = nil
	return b
}

// rendre remet devant l'entrée des octets non consommés.
func (l *lecteur) rendre(b []byte) {
	l.reste = append(append([]byte(nil), b...), l.reste...)
}

// disponible rend une touche déjà lue, sans attendre.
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

// touche attend la prochaine touche ; toucheTaille si le terminal change
// de taille entre-temps.
func (l *lecteur) touche() Touche {
	for {
		if t, ok := l.disponible(); ok {
			return t
		}
		// Début de séquence sans suite (Échap seul) : Annuler après un
		// court délai plutôt qu'à la touche suivante.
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
			l.reste = nil // la séquence incomplète entière
			return Touche{Code: toucheAnnuler}
		}
	}
}

// delaiEchap sépare Échap seul du début d'une séquence (flèche).
const delaiEchap = 100 * time.Millisecond

// decoder lit une touche au début de b ; n = 0 s'il faut plus d'octets.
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
		// Autre séquence : ignorée jusqu'à son octet final.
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

// Séquences ANSI employées.
const (
	ansiEffacer     = "\x1b[H\x1b[2J"
	ansiInverse     = "\x1b[7m"
	ansiGras        = "\x1b[1m"
	ansiNormal      = "\x1b[0m"
	ansiLigne       = "\r\x1b[K"
	ansiEcranMenu   = "\x1b[?1049h" // écran secondaire : le terminal est rendu intact
	ansiEcranNormal = "\x1b[?1049l"
)

// ecran écrit sur le terminal, en mode brut : chaque fin de ligne est
// \r\n ; hors locale UTF-8, les symboles passent en ASCII.
type ecran struct {
	w  io.Writer
	st style
}

func (e *ecran) ecrire(s string) { io.WriteString(e.w, e.st.texte(s)) }

func (e *ecran) ligne(s string) {
	e.ecrire(strings.ReplaceAll(s, "\n", "\r\n") + "\r\n")
}

// Tailles minimales du menu ; en dessous, le shell.
const (
	colonnesMin = 40
	lignesMin   = 12
)

// tailleTerminal rend la taille du terminal ; erreur si fd n'en est pas un.
func tailleTerminal(fd int) (cols, lignes int, err error) {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0, err
	}
	return int(ws.Col), int(ws.Row), nil
}

// modeBrut passe le terminal en mode brut (touche par touche, sans écho
// ni signaux) et rend de quoi le restaurer.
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
