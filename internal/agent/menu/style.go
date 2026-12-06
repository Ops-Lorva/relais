package menu

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Charte du hub dans le terminal : couleurs du thème sombre de relais.css
// (ruban jaune, accent bleu, voyants), en 24 bits, 256 ou 16 couleurs
// selon le terminal, ou sans couleur (NO_COLOR, TERM=dumb). Le fond du
// terminal n'est jamais touché.

// ton est le rôle d'un texte à l'écran.
type ton int

const (
	tonNormal ton = iota
	tonOK
	tonAttention
	tonErreur
	tonEteint // voyant gris : absent, non rattaché
	tonAccent
	tonAttenue
)

// couleur est une couleur du hub et ses replis.
type couleur struct {
	r, g, b uint8
	c16     int // code SGR de premier plan
}

var couleurs = map[ton]couleur{
	tonOK:        {0x35, 0xBF, 0x6E, 32},
	tonAttention: {0xF0, 0xB3, 0x3A, 33},
	tonErreur:    {0xE8, 0x62, 0x62, 31},
	tonEteint:    {0x93, 0xA3, 0xAE, 90},
	tonAccent:    {0x4C, 0xA8, 0xE0, 94},
	tonAttenue:   {0x93, 0xA3, 0xAE, 90},
}

// Ruban du hub : fond jaune, texte presque noir.
var (
	rubanFond  = couleur{0xF4, 0xD2, 0x3C, 33} // fond : 43
	rubanTexte = couleur{0x11, 0x11, 0x11, 30}
)

// style est la façon d'écrire d'une session : profondeur de couleur (0
// sans couleur, 16, 256 ou 24 bits) et jeu de caractères.
type style struct {
	couleurs int
	utf8     bool
}

// styleDepuis lit l'environnement de la session SSH.
func styleDepuis(env func(string) string) style {
	s := style{couleurs: 16}
	switch terme := env("TERM"); {
	case env("NO_COLOR") != "" || terme == "dumb":
		s.couleurs = 0
	case strings.EqualFold(env("COLORTERM"), "truecolor") || strings.EqualFold(env("COLORTERM"), "24bit"):
		s.couleurs = 24
	case strings.Contains(terme, "256color"):
		s.couleurs = 256
	}
	// La première variable définie décide, comme pour setlocale.
	for _, v := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if l := strings.ToLower(env(v)); l != "" {
			s.utf8 = strings.Contains(l, "utf-8") || strings.Contains(l, "utf8")
			break
		}
	}
	return s
}

// sgr rend la séquence d'une couleur, en fond ou en premier plan.
func (s style) sgr(c couleur, fond bool) string {
	switch s.couleurs {
	case 24:
		if fond {
			return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c.r, c.g, c.b)
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.r, c.g, c.b)
	case 256:
		if fond {
			return fmt.Sprintf("\x1b[48;5;%dm", proche256(c.r, c.g, c.b))
		}
		return fmt.Sprintf("\x1b[38;5;%dm", proche256(c.r, c.g, c.b))
	case 16:
		if fond {
			return fmt.Sprintf("\x1b[%dm", c.c16+10)
		}
		return fmt.Sprintf("\x1b[%dm", c.c16)
	}
	return ""
}

// teinte écrit texte dans la couleur de t ; tel quel sans couleur.
func (s style) teinte(t ton, texte string) string {
	c, ok := couleurs[t]
	if !ok || s.couleurs == 0 || texte == "" {
		return texte
	}
	return s.sgr(c, false) + texte + ansiNormal
}

// ruban écrit texte sur le ruban jaune du hub ; en vidéo inverse sans
// couleur.
func (s style) ruban(texte string) string {
	if s.couleurs == 0 {
		return ansiInverse + texte + ansiNormal
	}
	return s.sgr(rubanFond, true) + s.sgr(rubanTexte, false) + texte + ansiNormal
}

// signes remplacent les pastilles sans couleur.
var signes = map[ton]string{tonOK: "+", tonAttention: "!", tonErreur: "x", tonEteint: "-"}

// pastille rend le voyant d'un état : un rond de couleur, ou un signe.
func (s style) pastille(t ton) string {
	if s.couleurs == 0 {
		return signes[t]
	}
	return s.teinte(t, "●")
}

// ascii : équivalents d'un caractère des symboles de l'interface, hors
// locale UTF-8.
var ascii = strings.NewReplacer(
	"●", "*", "▌", ">", "·", "-", "↑", "^", "↓", "v", "›", ">", "✓", "+", "✗", "x", "○", "o",
	"•", "*", "—", "-", "–", "-", "…", ".", "▸", ">", "‑", "-", "→", ">", "«", "\"", "»", "\"",
)

// texte adapte s au jeu de caractères du terminal.
func (s style) texte(t string) string {
	if s.utf8 {
		return t
	}
	return ascii.Replace(t)
}

// proche256 rend la couleur la plus proche de la palette xterm 256 (cube
// 6×6×6 et gris).
func proche256(r, g, b uint8) int {
	niveaux := [6]int{0, 95, 135, 175, 215, 255}
	proche := func(v uint8) int {
		m := 0
		for i, n := range niveaux {
			if abs(int(v)-n) < abs(int(v)-niveaux[m]) {
				m = i
			}
		}
		return m
	}
	ir, ig, ib := proche(r), proche(g), proche(b)
	ecart := func(x, y, z int) int {
		return (int(r)-x)*(int(r)-x) + (int(g)-y)*(int(g)-y) + (int(b)-z)*(int(b)-z)
	}
	meilleur, d := 16+36*ir+6*ig+ib, ecart(niveaux[ir], niveaux[ig], niveaux[ib])
	for i := range 24 {
		v := 8 + 10*i
		if e := ecart(v, v, v); e < d {
			meilleur, d = 232+i, e
		}
	}
	return meilleur
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// visible rend le nombre de caractères affichés de s, séquences ANSI
// exclues.
func visible(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j + 1
			continue
		}
		_, t := utf8.DecodeRuneInString(s[i:])
		i += t
		n++
	}
	return n
}

// tronquer coupe un texte sans séquence ANSI à n caractères, « … » compris.
func tronquer(s string, n int) string {
	if largeur(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// completer allonge s (texte affiché) d'espaces jusqu'à n caractères.
func completer(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-visible(s)))
}
