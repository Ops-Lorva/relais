package ecranweb

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

const (
	// maxMasks bounds the passwords typed in one screen: past it, a fill
	// is refused (fillLimit) rather than an earlier password forgotten.
	maxMasks = 64
	// maskLevels: an address is read raw, then decoded up to three times
	// (%2521 → %21 → !).
	maskLevels = 4
	// maskBase64Min: shorter passwords are not looked for in base64, where
	// a few characters would match by chance; from 6 bytes, each alignment
	// leaves at least maskBase64Core characters that only depend on it.
	maskBase64Min  = 6
	maskBase64Core = 7
	// shortSecret: a password shorter than that is not looked for in the
	// scheme nor in the host:port. These are a few characters of letters,
	// digits, dots and colons ("https://", "192.168.1.10:8443"), where 1 to
	// 7 characters turn up by chance and the masking would make the address
	// unreadable; 8 and more only turn up there on purpose.
	shortSecret = 8
)

// maskIn replaces in address each secret, whatever the way the address
// carries it: raw, each byte raw or %XX (any case), a space as + or %20,
// encoded up to three times, anywhere (path, query, fragment, userinfo),
// or, from 6 bytes, in standard or URL base64 at any alignment, itself
// encoded or not; in the host, whatever its case. The comparison takes a
// space and a + for one another: it may mask a little more, never less.
// A password under shortSecret bytes is not looked for in the scheme nor
// in the host:port. Not covered: other transformations a page may apply
// (hashing, encryption, other bases, a password split in pieces, a name
// turned into punycode). Its cost is linear in the address for each
// secret and level.
func maskIn(address string, secrets []string) string {
	var spans [][2]int
	schemeEnd, hostStart, hostEnd := authority(address)
	levels := decodeLevels(address)
	for _, s := range secrets {
		short := len(s) < shortSecret
		add := func(from, to int) {
			if short && (from < schemeEnd || from < hostEnd && to > hostStart) {
				return
			}
			spans = append(spans, [2]int{from, to})
		}
		for _, p := range maskPatterns(s) {
			p = fold(p)
			for _, l := range levels {
				for from := 0; ; {
					i := strings.Index(l.text[from:], p)
					if i < 0 {
						break
					}
					i += from
					add(l.from[i], l.to[i+len(p)-1])
					from = i + 1
				}
			}
		}
		// The browser writes the host in lower case.
		if !short && hostStart >= 0 {
			host, p := asciiLower(address[hostStart:hostEnd]), asciiLower(s)
			for from := 0; ; {
				i := strings.Index(host[from:], p)
				if i < 0 {
					break
				}
				i += from
				add(hostStart+i, hostStart+i+len(p))
				from = i + 1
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
		if last-first+1 < maskBase64Core {
			continue
		}
		core := e[first : last+1]
		l = append(l, core, strings.NewReplacer("+", "-", "/", "_").Replace(core))
	}
	return l
}

// authority returns where the scheme ends ("https://") and where the
// host:port starts and ends in address; -1 without an authority.
func authority(address string) (schemeEnd, hostStart, hostEnd int) {
	i := strings.Index(address, "://")
	if i <= 0 || strings.IndexFunc(address[:i], func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '+' || r == '-' || r == '.')
	}) >= 0 {
		return -1, -1, -1
	}
	schemeEnd, hostEnd = i+3, len(address)
	if j := strings.IndexAny(address[schemeEnd:], "/?#"); j >= 0 {
		hostEnd = schemeEnd + j
	}
	hostStart = schemeEnd
	if k := strings.LastIndexByte(address[schemeEnd:hostEnd], '@'); k >= 0 {
		hostStart = schemeEnd + k + 1
	}
	return schemeEnd, hostStart, hostEnd
}

// displayURL is the address the bar shows: masked (maskIn), then cut to
// screenproto.MaxURL. An address relais-screen cut (cut, or one of at
// least MaxURL from a relais-screen that does not give long addresses)
// may end on a piece of a password the masking could not recognise: the
// bar then stops before the last parameter or path segment.
func displayURL(raw string, cut, long bool, masks []string) string {
	if !long && len(raw) > screenproto.MaxURL-utf8.UTFMax {
		cut = true
	}
	m := maskIn(raw, masks)
	if !cut && len(m) <= screenproto.MaxURL {
		return m
	}
	for len(m) > screenproto.MaxURL {
		_, k := utf8.DecodeLastRuneInString(m)
		m = m[:len(m)-k]
	}
	_, _, hostEnd := authority(m)
	if hostEnd < 0 {
		return ""
	}
	if i := strings.LastIndexAny(m, "?&#"); i > hostEnd {
		return m[:i]
	}
	if i := strings.LastIndexByte(m, '/'); i >= hostEnd {
		return m[:i+1]
	}
	return m[:hostEnd]
}

// asciiLower lowers A-Z only: the offsets stay those of s.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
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
