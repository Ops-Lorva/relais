package i18n

import (
	"fmt"
	"regexp"
	"strings"
)

// Erreur links an error message kept in French, given by its fmt format
// (%s, %v, %q, %d), to the key that translates it: the message's values
// become {0}, {1}… The format is that of the code that produces the
// message: the text is only written once.
type Erreur struct{ Format, Cle string }

// Erreurs translates on display the errors kept as French text (error
// column, log detail), without changing what is kept.
type Erreurs struct{ motifs []motifErreur }

type motifErreur struct {
	re  *regexp.Regexp
	cle string
}

// NouvellesErreurs returns the translator of the given formats, in order:
// the first that recognises a message translates it. Panics on an
// unsupported format verb: the tables are in the code, it is a bug.
func NouvellesErreurs(tables ...[]Erreur) *Erreurs {
	e := &Erreurs{}
	for _, l := range tables {
		for _, x := range l {
			e.motifs = append(e.motifs, motifErreur{regexp.MustCompile("^" + motifDe(x.Format) + "$"), x.Cle})
		}
	}
	return e
}

// motifDe returns the expression that recognises the format's messages,
// one value per group.
func motifDe(format string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(format, '%')
		if i < 0 || i == len(format)-1 {
			b.WriteString(regexp.QuoteMeta(format))
			return b.String()
		}
		b.WriteString(regexp.QuoteMeta(format[:i]))
		switch format[i+1] {
		case 's', 'v':
			b.WriteString(`(.+?)`)
		case 'q':
			b.WriteString(`("(?:[^"\\]|\\.)*")`)
		case 'd':
			b.WriteString(`(-?[0-9]+)`)
		case '%':
			b.WriteString(`%`)
		default:
			panic(fmt.Sprintf("i18n: format %q : verbe %%%c non pris en charge", format, format[i+1]))
		}
		format = format[i+2:]
	}
}

// Traduire returns texte in the language: each line, and each "; "
// segment of a line, is recognised whole or after a "chemin : " prefix,
// which is kept. What is not recognised, or has no translation in the
// language, passes as is.
func (e *Erreurs) Traduire(langue, texte string) string { return e.traduire(global, langue, texte) }

func (e *Erreurs) traduire(r *registre, langue, texte string) string {
	lignes := strings.Split(texte, "\n")
	for i, l := range lignes {
		segments := strings.Split(l, " ; ")
		for j, s := range segments {
			segments[j] = e.segment(r, langue, s)
		}
		lignes[i] = strings.Join(segments, " ; ")
	}
	return strings.Join(lignes, "\n")
}

// segment translates s, whole or after the shortest "… : " prefix.
func (e *Erreurs) segment(r *registre, langue, s string) string {
	for debut := 0; ; {
		for _, m := range e.motifs {
			g := m.re.FindStringSubmatch(s[debut:])
			if g == nil {
				continue
			}
			r.mu.RLock()
			texte, ok := r.chaines[langue][m.cle]
			r.mu.RUnlock()
			if !ok {
				return s
			}
			args := make([]any, len(g)-1)
			for k, v := range g[1:] {
				args[k] = v
			}
			return s[:debut] + remplacer(texte, args)
		}
		k := strings.Index(s[debut:], " : ")
		if k < 0 {
			return s
		}
		debut += k + len(" : ")
	}
}
