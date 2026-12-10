package local

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os/user"
	"strconv"
	"strings"
)

// CompteTech is the technicians' SSH login account.
const CompteTech = "tech"

// uidsAdmis returns the uids served on the socket: root and tech.
// Replaced in tests.
var uidsAdmis = func() []uint32 {
	l := []uint32{0}
	if u, err := user.Lookup(CompteTech); err == nil {
		if n, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			l = append(l, uint32(n))
		}
	}
	return l
}

// errCleMalformee: the line is not "type base64 [comment]" with a blob of
// the same type.
var errCleMalformee = errors.New("clé SSH mal formée")

// EmpreinteCle returns the "SHA256:…" fingerprint (OpenSSH format) of a
// public key line "type base64 [comment]". The announced type must be
// the blob's: a line with options is refused.
func EmpreinteCle(ligne string) (string, error) {
	champs := strings.Fields(ligne)
	if len(champs) < 2 {
		return "", errCleMalformee
	}
	blob, err := base64.StdEncoding.DecodeString(champs[1])
	if err != nil || len(blob) < 4 {
		return "", errCleMalformee
	}
	n := binary.BigEndian.Uint32(blob)
	if uint64(n) > uint64(len(blob)-4) || string(blob[4:4+n]) != champs[0] {
		return "", errCleMalformee
	}
	s := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(s[:]), nil
}

// identiteSSH returns the identity of a caller of the socket: always the
// tech account, anonymous. Nothing verifiable ties the call to the key
// accepted by sshd: SSH_USER_AUTH belongs to tech, a public key is not a
// secret, and tech is root through sudo (sudoers-relais), hence able to
// forge anything a component of the box would record. A named identity
// only comes from technician mode (identifier and PIN).
func identiteSSH() Identite {
	return Identite{Identifiant: CompteTech, Nom: CompteTech + " (SSH)", Origine: "ssh"}
}
