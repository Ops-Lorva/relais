package i18n

import (
	"fmt"
	"regexp"
	"strings"
)

// Erreur relie un message d'erreur gardé en français, donné par son format
// fmt (%s, %v, %q, %d), à la clé qui le traduit : les valeurs du message
// deviennent {0}, {1}… Le format est celui du code qui produit le message :
// le texte n'est écrit qu'une fois.
type Erreur struct{ Format, Cle string }

// Erreurs traduit à l'affichage des erreurs gardées en texte français
// (colonne d'erreur, détail du journal), sans changer ce qui est gardé.
type Erreurs struct{ motifs []motifErreur }

type motifErreur struct {
	re  *regexp.Regexp
	cle string
}

// NouvellesErreurs rend le traducteur des formats donnés, dans l'ordre :
// le premier qui reconnaît un message le traduit. Panique sur un verbe de
// format non pris en charge : les tables sont dans le code, c'est un bug.
func NouvellesErreurs(tables ...[]Erreur) *Erreurs {
	e := &Erreurs{}
	for _, l := range tables {
		for _, x := range l {
			e.motifs = append(e.motifs, motifErreur{regexp.MustCompile("^" + motifDe(x.Format) + "$"), x.Cle})
		}
	}
	return e
}

// motifDe rend l'expression qui reconnaît les messages du format, une
// valeur par groupe.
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

// Traduire rend texte dans la langue : chaque ligne, et chaque segment
// « ; » d'une ligne, est reconnu en entier ou après un préfixe
// « chemin : », qui est gardé. Ce qui n'est pas reconnu, ou n'a pas de
// traduction dans la langue, passe tel quel.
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

// segment traduit s, en entier ou après le plus court préfixe « … : ».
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
