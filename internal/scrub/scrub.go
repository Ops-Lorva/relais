// Package scrub removes secrets from the output of a device, and from
// the command lines an AI sent to it, before they are stored or shown
// (MCP server, step 3). Two layers on complete, already cleaned lines:
// the values the hub injected (and their escaped forms), then the
// patterns of configurations that hold a secret, replacing only the
// secret token so the line stays readable.
//
// Limits: the patterns cover the syntaxes they know (IOS, NX-OS,
// ArubaOS-Switch, AOS-CX, Comware, Linux); another syntax, an encoded
// secret (base64, hexdump) or a secret cut by a line break goes
// through. A bare number after "key" is taken for a key-chain number
// and kept. No entropy heuristic.
package scrub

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

// Mask replaces a secret.
const Mask = "●●●●"

// Scrubber scrubs the lines of one output, in order: a private key block
// spans several calls to Line. Not safe for concurrent use.
type Scrubber struct {
	values *strings.Replacer
	inKey  bool
	// firstColumn: the output lists SNMP communities (ForCommand).
	firstColumn bool
}

// New returns a scrubber that also masks the given values (password,
// enable, SNMP community, each line of an SSH key) and their usual
// escaped forms. Empty values are ignored.
func New(values ...string) *Scrubber {
	seen := map[string]bool{}
	var l []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			l = append(l, v)
		}
	}
	for _, v := range values {
		for _, f := range forms(v) {
			add(f)
		}
		if strings.Contains(v, "\n") {
			for _, line := range strings.Split(v, "\n") {
				add(strings.TrimSpace(line))
			}
		}
	}
	s := &Scrubber{}
	if len(l) > 0 {
		sort.SliceStable(l, func(i, j int) bool { return len(l[i]) > len(l[j]) })
		pairs := make([]string, 0, 2*len(l))
		for _, v := range l {
			pairs = append(pairs, v, Mask)
		}
		s.values = strings.NewReplacer(pairs...)
	}
	return s
}

// ForCommand prepares s for the output of command line cmd: when cmd
// lists SNMP communities (show snmp…, display snmp-agent…), whose rows
// the patterns cannot tell from others, the first column of every row is
// masked too. Returns s.
func (s *Scrubber) ForCommand(cmd string) *Scrubber {
	w := strings.Fields(strings.ToLower(cmd))
	for len(w) > 1 && w[0] == "do" {
		w = w[1:]
	}
	s.firstColumn = len(w) > 1 && (len(w[0]) >= 2 && strings.HasPrefix("show", w[0]) || len(w[0]) >= 3 && strings.HasPrefix("display", w[0])) &&
		(strings.HasPrefix(w[1], "snmp") || len(w[1]) >= 2 && strings.HasPrefix("snmp", w[1]))
	return s
}

// maskFirstColumn masks the first word of line, unless it is a
// separator (dashes, equals signs) or masked already.
func maskFirstColumn(line string) string {
	start := len(line) - len(strings.TrimLeft(line, " \t"))
	end := start
	for end < len(line) && line[end] != ' ' && line[end] != '\t' {
		end++
	}
	w := line[start:end]
	if w == "" || w == Mask || strings.Trim(w, "-=_+") == "" {
		return line
	}
	return line[:start] + Mask + line[end:]
}

// Command scrubs a command line by the patterns alone, for the journal
// and the approval page.
func Command(cmd string) string { return New().Line(cmd) }

// Line scrubs one line, without its line ending.
func (s *Scrubber) Line(line string) string {
	if s.inKey {
		if keyEnd.MatchString(line) {
			s.inKey = false
			return line
		}
		return Mask
	}
	if keyBegin.MatchString(line) {
		s.inKey = !keyEnd.MatchString(line)
		return line
	}
	if s.values != nil {
		line = s.values.Replace(line)
	}
	line = patterns(line)
	if s.firstColumn {
		line = maskFirstColumn(line)
	}
	return line
}

// Text scrubs a whole output, line by line, keeping its line endings.
func (s *Scrubber) Text(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		body, cr := strings.CutSuffix(l, "\r")
		lines[i] = s.Line(body)
		if cr {
			lines[i] += "\r"
		}
	}
	return strings.Join(lines, "\n")
}

// forms returns v and its common escaped forms: JSON, Go string, URL
// (query and path), HTML, shell (backslashes, single quotes), as the
// agent's script masking does.
func forms(v string) []string {
	if v == "" {
		return nil
	}
	l := []string{v, url.QueryEscape(v), url.PathEscape(v), html.EscapeString(v),
		strings.ReplaceAll(v, "'", `'\''`), shellEscape(v)}
	if q := strconv.Quote(v); len(q) >= 2 {
		l = append(l, q[1:len(q)-1])
	}
	if b, err := json.Marshal(v); err == nil {
		l = append(l, string(b[1:len(b)-1]))
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) == nil {
		j := strings.TrimSpace(b.String())
		l = append(l, j[1:len(j)-1])
	}
	return l
}

// shellEscape escapes with a backslash any ASCII character outside
// [A-Za-z0-9_./:@,+=%-] (bash's printf %q).
func shellEscape(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r < utf8.RuneSelf && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:@,+=%-", r)) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
