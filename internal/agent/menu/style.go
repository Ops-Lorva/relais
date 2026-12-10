package menu

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// The hub's look in the terminal: colours of the dark theme of
// relais.css (yellow ribbon, blue accent, status lights), in 24 bits, 256
// or 16 colours depending on the terminal, or without colour (NO_COLOR,
// TERM=dumb). The terminal's background is never touched.

// ton is the role of a text on the screen.
type ton int

const (
	tonNormal ton = iota
	tonOK
	tonAttention
	tonErreur
	tonEteint // grey light: absent, not attached
	tonAccent
	tonAttenue
)

// couleur is a hub colour and its fallbacks.
type couleur struct {
	r, g, b uint8
	c16     int // foreground SGR code
}

var couleurs = map[ton]couleur{
	tonOK:        {0x35, 0xBF, 0x6E, 32},
	tonAttention: {0xF0, 0xB3, 0x3A, 33},
	tonErreur:    {0xE8, 0x62, 0x62, 31},
	tonEteint:    {0x93, 0xA3, 0xAE, 90},
	tonAccent:    {0x4C, 0xA8, 0xE0, 94},
	tonAttenue:   {0x93, 0xA3, 0xAE, 90},
}

// Hub ribbon: yellow background, almost black text.
var (
	rubanFond  = couleur{0xF4, 0xD2, 0x3C, 33} // background: 43
	rubanTexte = couleur{0x11, 0x11, 0x11, 30}
)

// style is a session's way of writing: colour depth (0 without colour,
// 16, 256 or 24 bits) and character set.
type style struct {
	couleurs int
	utf8     bool
}

// styleDepuis reads the environment of the SSH session.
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
	// The first variable set decides, as for setlocale.
	for _, v := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if l := strings.ToLower(env(v)); l != "" {
			s.utf8 = strings.Contains(l, "utf-8") || strings.Contains(l, "utf8")
			break
		}
	}
	return s
}

// sgr returns the sequence of a colour, as background or foreground.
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

// teinte writes texte in t's colour; as is without colour.
func (s style) teinte(t ton, texte string) string {
	c, ok := couleurs[t]
	if !ok || s.couleurs == 0 || texte == "" {
		return texte
	}
	return s.sgr(c, false) + texte + ansiNormal
}

// ruban writes texte on the hub's yellow ribbon; in reverse video without
// colour.
func (s style) ruban(texte string) string {
	if s.couleurs == 0 {
		return ansiInverse + texte + ansiNormal
	}
	return s.sgr(rubanFond, true) + s.sgr(rubanTexte, false) + texte + ansiNormal
}

// signes replace the dots without colour.
var signes = map[ton]string{tonOK: "+", tonAttention: "!", tonErreur: "x", tonEteint: "-"}

// pastille returns the light of a state: a coloured dot, or a sign.
func (s style) pastille(t ton) string {
	if s.couleurs == 0 {
		return signes[t]
	}
	return s.teinte(t, "●")
}

// ascii: one-character equivalents of the interface's symbols, outside a
// UTF-8 locale.
var ascii = strings.NewReplacer(
	"●", "*", "▌", ">", "·", "-", "↑", "^", "↓", "v", "›", ">", "✓", "+", "✗", "x", "○", "o",
	"•", "*", "—", "-", "–", "-", "…", ".", "▸", ">", "‑", "-", "→", ">", "«", "\"", "»", "\"",
)

// texte adapts s to the terminal's character set.
func (s style) texte(t string) string {
	if s.utf8 {
		return t
	}
	return ascii.Replace(t)
}

// proche256 returns the closest colour of the xterm 256 palette (6×6×6
// cube and greys).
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

// visible returns the number of displayed characters of s, ANSI sequences
// excluded.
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

// tronquer cuts a text without ANSI sequences to n characters, "…"
// included.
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

// completer pads s (displayed text) with spaces up to n characters.
func completer(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-visible(s)))
}
