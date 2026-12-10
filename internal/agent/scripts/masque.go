package scripts

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Masque replaces any secret value in a script's output.
const Masque = "●●●●"

// masque replaces the secrets of an execution, and their common escaped
// forms, with Masque (decision 5).
type masque struct {
	motifs []string // from the longest to the shortest
	r      *strings.Replacer
}

func nouveauMasque(secrets []string) *masque {
	vus := map[string]bool{}
	var motifs []string
	ajouter := func(s string) {
		if s != "" && !vus[s] {
			vus[s] = true
			motifs = append(motifs, s)
		}
	}
	for _, s := range secrets {
		for _, f := range formes(s) {
			ajouter(f)
		}
		// Multi-line secret (SSH key): the output is read line by line, each
		// line is masked.
		if strings.Contains(s, "\n") {
			for _, l := range strings.Split(s, "\n") {
				ajouter(strings.TrimSpace(l))
			}
		}
	}
	sort.SliceStable(motifs, func(i, j int) bool { return len(motifs[i]) > len(motifs[j]) })
	m := &masque{motifs: motifs}
	if len(motifs) > 0 {
		paires := make([]string, 0, 2*len(motifs))
		for _, s := range motifs {
			paires = append(paires, s, Masque)
		}
		m.r = strings.NewReplacer(paires...)
	}
	return m
}

// formes returns s and its common escaped forms: JSON (with and without
// HTML escaping), Go string, URL (query and path), HTML, shell
// (backslashes, single quotes).
func formes(s string) []string {
	if s == "" {
		return nil
	}
	l := []string{s, url.QueryEscape(s), url.PathEscape(s), html.EscapeString(s),
		strings.ReplaceAll(s, "'", `'\''`), shellEchappe(s)}
	if q := strconv.Quote(s); len(q) >= 2 {
		l = append(l, q[1:len(q)-1])
	}
	if b, err := json.Marshal(s); err == nil {
		l = append(l, string(b[1:len(b)-1]))
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(s) == nil {
		j := strings.TrimSpace(b.String())
		l = append(l, j[1:len(j)-1])
	}
	return l
}

// shellEchappe escapes with a backslash any ASCII character outside
// [A-Za-z0-9_./:@,+=%-] (bash's printf %q).
func shellEchappe(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < utf8.RuneSelf && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:@,+=%-", r)) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (m *masque) remplacer(s string) string {
	if m == nil || m.r == nil {
		return s
	}
	return m.r.Replace(s)
}

// longueurMax returns the length of the longest pattern.
func (m *masque) longueurMax() int {
	if m == nil || len(m.motifs) == 0 {
		return 0
	}
	return len(m.motifs[0])
}

// limiteLigne: a longer line is cut forcibly.
const limiteLigne = 64 << 10

// decoupeur assembles the pieces read on an output into masked lines. A
// secret cut between two reads is masked: only a complete line, or a line
// that is too long minus an overlap buffer (length of the longest
// pattern), is emitted.
type decoupeur struct {
	m      *masque
	ligne  func(string)
	tampon []byte
	limite int
}

func nouveauDecoupeur(m *masque, ligne func(string)) *decoupeur {
	return &decoupeur{m: m, ligne: ligne, limite: limiteLigne}
}

func (d *decoupeur) ecrire(b []byte) {
	d.tampon = append(d.tampon, b...)
	for {
		i := bytes.IndexByte(d.tampon, '\n')
		if i < 0 {
			break
		}
		d.emettre(d.tampon[:i])
		d.tampon = d.tampon[i+1:]
	}
	for len(d.tampon) > d.limite {
		c := d.coupure()
		if c <= 0 {
			break
		}
		d.emettre(d.tampon[:c])
		d.tampon = d.tampon[c:]
	}
	// The buffer keeps its slot: we restart from a compact copy.
	d.tampon = append([]byte(nil), d.tampon...)
}

// coupure returns where to cut a buffer that is too long: the limit,
// moved back to keep enough to recognise a started secret, moved forward
// past a secret straddling it, never in the middle of a character.
func (d *decoupeur) coupure() int {
	garde := max(d.m.longueurMax()-1, 0)
	c := min(d.limite, len(d.tampon)-garde)
	if c <= 0 {
		return 0
	}
	s := string(d.tampon)
	for _, motif := range d.m.motifs {
		for debut := 0; ; {
			i := strings.Index(s[debut:], motif)
			if i < 0 {
				break
			}
			i += debut
			if i < c && i+len(motif) > c {
				c = i + len(motif)
			}
			debut = i + 1
		}
	}
	for c > 0 && c < len(s) && !utf8.RuneStart(s[c]) {
		c--
	}
	return c
}

func (d *decoupeur) emettre(b []byte) {
	d.ligne(d.m.remplacer(strings.TrimSuffix(string(b), "\r")))
}

// fermer emits the last line, without a line ending.
func (d *decoupeur) fermer() {
	if len(d.tampon) > 0 {
		d.emettre(d.tampon)
		d.tampon = nil
	}
}
