package ecranweb

import (
	"encoding/base64"
	"strings"
)

const (
	// maxMasks bounds the passwords a screen masks; the oldest goes first.
	maxMasks = 16
	// maskLevels: an address is read raw, then decoded up to three times
	// (%2521 → %21 → !).
	maskLevels = 4
	// maskBase64Min: shorter passwords are not looked for in base64, where
	// a few characters would match by chance.
	maskBase64Min = 6
)

// maskIn replaces in address each secret, whatever the way the address
// carries it: raw, each byte raw or %XX (any case), a space as + or %20,
// encoded up to three times, anywhere (path, query, fragment, userinfo),
// or in standard or URL base64 at any alignment, itself encoded or not.
// The comparison takes a space and a + for one another: it may mask a
// little more, never less. Not covered: other transformations a page may
// apply (hashing, encryption, other bases, a password split in pieces).
// Its cost is linear in the address for each secret and level.
func maskIn(address string, secrets []string) string {
	var spans [][2]int
	levels := decodeLevels(address)
	for _, s := range secrets {
		for _, p := range maskPatterns(s) {
			p = fold(p)
			for _, l := range levels {
				for from := 0; ; {
					i := strings.Index(l.text[from:], p)
					if i < 0 {
						break
					}
					i += from
					spans = append(spans, [2]int{l.from[i], l.to[i+len(p)-1]})
					from = i + 1
				}
			}
		}
	}
	if len(spans) == 0 {
		return address
	}
	// Mark the masked bytes, then rebuild.
	cover := make([]bool, len(address))
	for _, sp := range spans {
		for i := sp[0]; i < sp[1]; i++ {
			cover[i] = true
		}
	}
	var b strings.Builder
	for i := 0; i < len(address); {
		if !cover[i] {
			b.WriteByte(address[i])
			i++
			continue
		}
		b.WriteString(masked)
		for i < len(address) && cover[i] {
			i++
		}
	}
	return b.String()
}

// level is an address decoded a number of times: text, folded, and for
// each of its bytes the span of the address it comes from.
type level struct {
	text     string
	from, to []int
}

// decodeLevels returns the address raw, then decoded again and again
// while %XX remain, maskLevels at most.
func decodeLevels(address string) []level {
	l := level{text: fold(address), from: make([]int, len(address)), to: make([]int, len(address))}
	for i := 0; i < len(address); i++ {
		l.from[i], l.to[i] = i, i+1
	}
	levels := []level{l}
	for len(levels) < maskLevels {
		next, changed := decodeOnce(levels[len(levels)-1])
		if !changed {
			break
		}
		levels = append(levels, next)
	}
	return levels
}

// decodeOnce turns each %XX of l into the byte it stands for.
func decodeOnce(l level) (level, bool) {
	var b []byte
	var n level
	changed := false
	for i := 0; i < len(l.text); i++ {
		if l.text[i] == '%' && i+2 < len(l.text) && isHex(l.text[i+1]) && isHex(l.text[i+2]) {
			b = append(b, unhex(l.text[i+1])<<4|unhex(l.text[i+2]))
			n.from, n.to = append(n.from, l.from[i]), append(n.to, l.to[i+2])
			i += 2
			changed = true
			continue
		}
		b = append(b, l.text[i])
		n.from, n.to = append(n.from, l.from[i]), append(n.to, l.to[i])
	}
	n.text = fold(string(b))
	return n, changed
}

// maskPatterns returns what to look for: the secret, and its base64 at
// the three alignments, standard and URL, the characters that only depend
// on the secret.
func maskPatterns(secret string) []string {
	if secret == "" {
		return nil
	}
	l := []string{secret}
	if len(secret) < maskBase64Min {
		return l
	}
	for k := 0; k < 3; k++ {
		e := base64.RawStdEncoding.EncodeToString(append(make([]byte, k), secret...))
		// Character i holds bits [6i, 6i+6): keep those inside the
		// secret's bits [8k, 8(k+len)).
		first := (8*k + 5) / 6
		last := (8*(k+len(secret)))/6 - 1
		if last-first+1 < 8 {
			continue
		}
		core := e[first : last+1]
		l = append(l, core, strings.NewReplacer("+", "-", "/", "_").Replace(core))
	}
	return l
}

// fold reads a + as a space: query strings write a space so.
func fold(s string) string { return strings.ReplaceAll(s, "+", " ") }

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c <= '9':
		return c - '0'
	case c <= 'F':
		return c - 'A' + 10
	}
	return c - 'a' + 10
}
