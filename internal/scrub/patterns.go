package scrub

import (
	"regexp"
	"strings"
)

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)
	keyEnd   = regexp.MustCompile(`-----END `)
	// cryptHash: $1$, $5$, $6$, $y$, IOS types 8 and 9, Comware $h$ and $c$.
	cryptHash = regexp.MustCompile(`\$(?:1|2[aby]?|5|6|7|8|9|y|gy|sha1|md5|[hc]\$\d)\$[A-Za-z0-9./$=+_-]+`)
	// showCommunity: IOS show snmp community.
	showCommunity = regexp.MustCompile(`(?i)(community (?:name|index|securityname):\s*)(\S+)`)
	// shadowLine: user:hash:… of /etc/shadow (or passwd), at least 6 colons.
	shadowLine  = regexp.MustCompile(`^([a-z_][a-z0-9_.-]*\$?:)([^:]*)((?::[^:]*){5,})$`)
	smallNumber = regexp.MustCompile(`^\d{1,3}$`)
	// snmpHost: IOS and NX-OS snmp-server host, whose community (or v3
	// user) follows the address and its options.
	snmpHost = regexp.MustCompile(`(?i)^(\s*snmp-server\s+host\s+\S+\s+(?:vrf\s+\S+\s+)?(?:(?:traps|informs)\s+)?(?:version\s+(?:1|2c|3(?:\s+(?:auth|noauth|priv))?)\s+)?)(\S+)`)
	// authText: authentication text X (HSRP, VRRP, GLBP, their show output).
	authText = regexp.MustCompile(`(?i)(\bauthentication\s+text,?\s+(?:string\s+)?)(\S+)`)
	// fhrpAuth: standby 1 authentication X (text by default).
	fhrpAuth = regexp.MustCompile(`(?i)(\b(?:standby|glbp|vrrp)\s+(?:\d+\s+)?authentication\s+)(\S+)`)
	// colonValue: the outputs that print a secret after a colon (VTP
	// Password:, RADIUS Key :, Global Encryption Key :, Community:,
	// groupname: of show snmp group), as a word of its own
	// (!export-password: default is not one).
	colonValue = regexp.MustCompile(`(?i)((?:^|\s)(?:password|key|community|groupname|group\s+name)\s*:\s*)(\S+)`)
	// nhrpAuth: ip nhrp authentication X.
	nhrpAuth = regexp.MustCompile(`(?i)(\bnhrp\s+authentication\s+)(\S+)`)
	// urlCredentials: scheme://user:password@host.
	urlCredentials = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/:@]*:)([^\s/@]+)@`)
	// authorization: an HTTP Authorization header, with or without its scheme.
	authorization = regexp.MustCompile(`(?i)(\bauthorization\s*[:=]\s*(?:(?:bearer|basic|token|digest|negotiate)\s+)?)(\S+)`)
	// mysqlPassword: -pPASSWORD of the MySQL and MariaDB clients.
	mysqlPassword = regexp.MustCompile(`(\b(?:mysql|mysqldump|mysqladmin|mariadb|mariadb-dump)\b.*?\s-p)(\S+)`)
)

// notSNMPHostValue: words after snmp-server host that are options, not a
// community.
var notSNMPHostValue = map[string]bool{"use-vrf": true, "filter-vrf": true, "source-interface": true, "vrf": true,
	"traps": true, "informs": true, "version": true, "community": true, "udp-port": true}

// maskGroup2 replaces the second group of each match of re by Mask,
// except a value keep accepts.
func maskGroup2(re *regexp.Regexp, line string, keep func(v string) bool) string {
	return re.ReplaceAllStringFunc(line, func(m string) string {
		g := re.FindStringSubmatch(m)
		if keep != nil && keep(strings.ToLower(g[2])) || g[2] == Mask || strings.Trim(g[2], `"`) == Mask {
			return m
		}
		v := Mask
		if len(g[2]) >= 2 && g[2][0] == '"' && g[2][len(g[2])-1] == '"' {
			v = `"` + Mask + `"`
		}
		return g[1] + v
	})
}

// secretKeywords are followed, after modifiers, by a secret.
var secretKeywords = map[string]bool{
	"password": true, "secret": true, "passphrase": true, "pre-shared-key": true, "key-string": true,
	"authentication-key": true, "message-digest-key": true, "wpa-psk": true, "psk": true, "key": true,
	"community": true, "cipher": true, "auth": true, "priv": true, "auth-pass": true, "priv-pass": true,
	"password-encrypt": true, "authentication-mode": true, "privacy-mode": true, "server-key": true, "set-key": true,
	"area-password": true, "domain-password": true,
}

// modifiers may stand between a keyword and its secret: encryption
// type, algorithm, access. Skipped only if another word follows.
var modifiers = map[string]bool{
	"md5": true, "sha": true, "sha1": true, "sha2": true, "sha256": true, "sha384": true, "sha512": true,
	"des": true, "3des": true, "aes": true, "aes128": true, "aes192": true, "aes256": true, "cipher": true,
	"simple": true, "plain": true, "plaintext": true, "encrypted": true, "hash": true, "ciphertext": true,
	"hidden": true, "unencrypted": true, "ascii": true, "hex": true, "read": true, "write": true,
	"local": true, "remote": true, "manager": true, "operator": true, "authentication": true, "accounting": true,
	"hmac-md5": true,
}

// modifiersWithValue take the next word with them.
var modifiersWithValue = map[string]bool{"level": true, "role": true, "user-name": true}

// notSecret: a word after a keyword that says no secret follows.
var notSecret = map[string]bool{
	"address": true, "chain": true, "generate": true, "config-key": true, "zeroize": true, "encryption": true,
	"required": true, "recovery": true, "min-length": true, "minimum-length": true, "policy": true,
	"pubkey-chain": true, "mypubkey": true, "label": true, "storage": true, "history": true, "complexity": true,
	"aging": true, "timeout": true, "exchange": true,
}

// keyValueSuffixes: key=value words whose value is a secret.
var keyValueSuffixes = []string{"password", "passwd", "passphrase", "secret", "psk", "_key", "-key", "token"}

// patterns replaces the secret tokens a line's syntax shows.
func patterns(line string) string {
	line = cryptHash.ReplaceAllString(line, Mask)
	line = showCommunity.ReplaceAllString(line, "${1}"+Mask)
	line = maskGroup2(snmpHost, line, func(v string) bool { return notSNMPHostValue[v] })
	line = maskGroup2(authText, line, nil)
	line = maskGroup2(fhrpAuth, line, func(v string) bool { return v == "text" || v == "md5" || v == "key-chain" })
	line = maskGroup2(colonValue, line, nil)
	line = maskGroup2(nhrpAuth, line, nil)
	line = urlCredentials.ReplaceAllString(line, "${1}"+Mask+"@")
	line = maskGroup2(authorization, line, nil)
	line = maskGroup2(mysqlPassword, line, nil)
	if m := shadowLine.FindStringSubmatch(line); m != nil && len(m[2]) > 2 {
		line = m[1] + Mask + m[3]
	}
	return tokens(line)
}

type token struct{ start, end int }

// split returns the words of a line, a double-quoted string being one.
func split(line string) []token {
	var l []token
	for i := 0; i < len(line); {
		if line[i] == ' ' || line[i] == '\t' {
			i++
			continue
		}
		start := i
		if line[i] == '"' {
			if j := strings.IndexByte(line[i+1:], '"'); j >= 0 {
				i += j + 2
				l = append(l, token{start, i})
				continue
			}
		}
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		l = append(l, token{start, i})
	}
	return l
}

func tokens(line string) string {
	toks := split(line)
	word := func(i int) string { return strings.ToLower(strings.Trim(line[toks[i].start:toks[i].end], `"`)) }
	masked := make([]bool, len(toks))
	// keyValue: masked as key=value; any other masked token is masked
	// whole, an = in it (base64 padding) included.
	keyValue := make([]bool, len(toks))
	for i := range toks {
		w := word(i)
		if k, v, ok := strings.Cut(w, "="); ok && v != "" {
			for _, suf := range keyValueSuffixes {
				if strings.HasSuffix(k, suf) {
					masked[i], keyValue[i] = true, true
				}
			}
			continue
		}
		if !secretKeywords[w] {
			continue
		}
		j := i + 1
		for j < len(toks)-1 {
			m := word(j)
			if modifiersWithValue[m] && j+2 < len(toks) {
				j += 2
			} else if modifiers[m] || smallNumber.MatchString(m) {
				j++
			} else {
				break
			}
		}
		if j >= len(toks) {
			continue
		}
		c := word(j)
		switch {
		case c == Mask, notSecret[c], secretKeywords[c] && j < len(toks)-1, strings.HasSuffix(c, ":"):
		case w == "key" && j == len(toks)-1 && smallNumber.MatchString(c): // key 1 of a key chain
		default:
			masked[j] = true
		}
	}
	var b strings.Builder
	last := 0
	for i, t := range toks {
		if !masked[i] {
			continue
		}
		b.WriteString(line[last:t.start])
		raw := line[t.start:t.end]
		switch {
		case len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"':
			b.WriteString(`"` + Mask + `"`)
		case keyValue[i]:
			k, _, _ := strings.Cut(raw, "=")
			b.WriteString(k + "=" + Mask)
		default:
			b.WriteString(Mask)
		}
		last = t.end
	}
	b.WriteString(line[last:])
	return b.String()
}
