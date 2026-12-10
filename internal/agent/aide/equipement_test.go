package aide

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"sync"
)

// fauxEquipement imitates an IOS switch behind a console, SSH or telnet:
// identification (Username:, Password:), enable, pagination (--More--),
// echo of the commands.
type fauxEquipement struct {
	utilisateur, mdp, enable string
	login                    bool // asks for Username: and Password: (console, telnet)

	mu      sync.Mutex
	journal []string // lines received, passwords included
}

func (f *fauxEquipement) noter(l string) {
	f.mu.Lock()
	f.journal = append(f.journal, l)
	f.mu.Unlock()
}

func (f *fauxEquipement) recu() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.journal...)
}

// lecteurLignes reads lines ended by \r, \n or \r\n (\r NUL over telnet),
// without waiting for the byte that follows a \r.
type lecteurLignes struct {
	r       *bufio.Reader
	apresCR bool
}

func (l *lecteurLignes) lire() (string, error) {
	var b []byte
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return string(b), err
		}
		apres := l.apresCR
		l.apresCR = c == '\r'
		switch {
		case apres && len(b) == 0 && (c == '\n' || c == 0):
		case c == '\r', c == '\n':
			return string(b), nil
		default:
			b = append(b, c)
		}
	}
}

func (l *lecteurLignes) ReadByte() (byte, error) {
	for {
		c, err := l.r.ReadByte()
		if err != nil || !l.apresCR || (c != '\n' && c != 0) {
			l.apresCR = false
			return c, err
		}
		l.apresCR = false
	}
}

// servir plays the device on rw until "exit" or the end of the link.
func (f *fauxEquipement) servir(rw io.ReadWriter) {
	r := &lecteurLignes{r: bufio.NewReader(rw)}
	lireLigne := func(*lecteurLignes) (string, error) { return r.lire() }
	ecrire := func(s string) { io.WriteString(rw, s) }
	if f.login {
		ecrire("\r\nUser Access Verification\r\n\r\n")
		for essai := 0; ; essai++ {
			if essai == 3 {
				return
			}
			ecrire("Username: ")
			u, err := lireLigne(r)
			if err != nil {
				return
			}
			f.noter(u)
			ecrire(u + "\r\nPassword: ")
			p, err := lireLigne(r)
			if err != nil {
				return
			}
			f.noter(p)
			ecrire("\r\n")
			if u == f.utilisateur && p == f.mdp {
				break
			}
			ecrire("% Login invalid\r\n\r\n")
		}
	}
	prive, longueur := false, 10
	invite := func() {
		if prive {
			ecrire("Switch#")
		} else {
			ecrire("Switch>")
		}
	}
	invite()
	for {
		l, err := lireLigne(r)
		if err != nil {
			return
		}
		f.noter(l)
		ecrire(l + "\r\n")
		switch {
		case l == "exit":
			return
		case l == "enable" && !prive:
			ecrire("Password: ")
			p, err := lireLigne(r)
			if err != nil {
				return
			}
			f.noter(p)
			ecrire("\r\n")
			if p == f.enable {
				prive = true
			} else {
				ecrire("% Bad secrets\r\n\r\n")
			}
		case l == "terminal length 0":
			longueur = 0
		case strings.HasPrefix(l, "show run"):
			for i := 1; i <= 25; i++ {
				ecrire(fmt.Sprintf("ligne %d\r\n", i))
				if longueur > 0 && i%longueur == 0 && i < 25 {
					ecrire(" --More-- ")
					c, err := r.ReadByte()
					if err != nil {
						return
					}
					f.noter(fmt.Sprintf("<%c>", c))
					ecrire("\b\b\b\b\b\b\b\b\b\b        \b\b\b\b\b\b\b\b\b\b")
				}
			}
			ecrire("end\r\n")
		}
		invite()
	}
}
