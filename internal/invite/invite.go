// Package invite reads a device's host name from its IOS prompt
// ("sw-acces-01>", "sw-acces-01#", "sw(config-if)#"). It serves the agent
// (probe of a free console) and the hub (stream of an open console or SSH
// session). A read name declares nothing: it names the connection and the
// configuration files, nothing more.
package invite

import (
	"bytes"
	"regexp"
	"strings"
)

// TailleNom bounds a host name (a DNS label).
const TailleNom = 63

var (
	// motifInvite: name, optional configuration mode, ">" or "#", nothing
	// after except blanks. A command output does not get caught: only the
	// last line is read, and it must end on the prompt.
	motifInvite = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,62})(\([a-z-]+\))?[>#]\s*$`)
	motifNom    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
)

// Lire returns the host name carried by b's last non-empty line (line
// endings \n or \r), if that line is an IOS prompt; ok false otherwise
// (credential request, ROMMON, Unix shell, text after the prompt, control
// byte, name of more than 63 characters or outside [A-Za-z0-9._-]).
func Lire(b []byte) (nom string, ok bool) {
	for fin := len(b); fin > 0; {
		debut := bytes.LastIndexAny(b[:fin], "\r\n") + 1
		ligne := b[debut:fin]
		fin = debut - 1
		if len(bytes.TrimSpace(ligne)) == 0 {
			continue
		}
		m := motifInvite.FindSubmatch(ligne)
		if m == nil {
			return "", false
		}
		return string(m[1]), true
	}
	return "", false
}

// Propre returns s without surrounding blanks if it is an allowed host
// name (same characters and same bound as Lire, alphanumeric first
// character); ok false otherwise. A clean name goes as is into a file
// name.
func Propre(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !motifNom.MatchString(s) {
		return "", false
	}
	return s, true
}
