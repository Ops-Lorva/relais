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

// CompteTech est le compte de connexion SSH des techniciens.
const CompteTech = "tech"

// uidsAdmis rend les uid servis sur la socket : root et tech. Remplacé en
// test.
var uidsAdmis = func() []uint32 {
	l := []uint32{0}
	if u, err := user.Lookup(CompteTech); err == nil {
		if n, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			l = append(l, uint32(n))
		}
	}
	return l
}

// errCleMalformee : la ligne n'est pas « type base64 [commentaire] » avec
// un blob du même type.
var errCleMalformee = errors.New("clé SSH mal formée")

// EmpreinteCle rend l'empreinte « SHA256:… » (format d'OpenSSH) d'une
// ligne de clé publique « type base64 [commentaire] ». Le type annoncé
// doit être celui du blob : une ligne avec options est refusée.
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

// identiteSSH rend l'identité d'un appelant de la socket : toujours le
// compte tech, anonyme. Rien de vérifiable ne relie l'appel à la clé
// acceptée par sshd : SSH_USER_AUTH appartient à tech, une clé publique
// n'est pas un secret, et tech est root par sudo (sudoers-relais), donc
// capable de falsifier tout ce qu'un composant du boîtier enregistrerait.
// Une identité nommée ne vient que du mode technicien (identifiant et PIN).
func identiteSSH() Identite {
	return Identite{Identifiant: CompteTech, Nom: CompteTech + " (SSH)", Origine: "ssh"}
}
