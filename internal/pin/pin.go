// Package pin draws, validates and hashes the technicians' PIN codes. It
// is shared by the hub, which computes the hash, and the agent, which
// verifies it. No PIN in clear leaves this package other than through
// Generer.
package pin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// Default algorithm and costs of the hash.
const (
	AlgoArgon2id = "argon2id"

	memoire      = 19456 // KiB
	temps        = 2
	parallele    = 1
	tailleSel    = 16
	tailleSortie = 32

	longueurTiree = 8
	longueurMin   = 6 // existing PIN, from before the 8-digit rule
	longueurNeuf  = 8 // any new PIN (E1 of the v1 audit)
	longueurMax   = 12
)

// ErrFormat signals a PIN that does not have 6 to 12 ASCII digits.
var ErrFormat = errors.New("pin: 6 à 12 chiffres attendus")

// Parametres describe the computation of a hash, salt included.
type Parametres struct {
	Algo      string `json:"algo"`
	Sel       []byte `json:"sel"`
	Memoire   uint32 `json:"m"`
	Temps     uint32 `json:"t"`
	Parallele uint8  `json:"p"`
}

// Nouveaux returns the default parameters with a fresh random salt, to be
// drawn for each new PIN.
func Nouveaux() (Parametres, error) {
	sel := make([]byte, tailleSel)
	if _, err := rand.Read(sel); err != nil {
		return Parametres{}, err
	}
	return Parametres{Algo: AlgoArgon2id, Sel: sel, Memoire: memoire, Temps: temps, Parallele: parallele}, nil
}

// Valide says whether pin has 6 to 12 ASCII digits: the verification
// rule, which still accepts a PIN chosen before the 8-digit rule.
func Valide(pin string) bool {
	return chiffres(pin, longueurMin)
}

// ValideNouveau says whether pin has 8 to 12 ASCII digits: the rule for a
// drawn, chosen or changed PIN.
func ValideNouveau(pin string) bool {
	return chiffres(pin, longueurNeuf)
}

func chiffres(pin string, min int) bool {
	if len(pin) < min || len(pin) > longueurMax {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

// courants are frequent PINs no other rule catches.
var courants = map[string]bool{
	"112233": true, "159753": true, "147258": true, "258369": true,
	"369258": true, "852456": true, "789456": true, "102030": true,
	"121314": true, "131415": true, "100200": true, "198520": true,
}

// Trivial says whether pin is too easy to guess: a single repeated digit,
// increasing or decreasing sequence (cyclic: 890123), repeated pattern of
// period 2 or 3, or common PIN.
func Trivial(pin string) bool {
	if courants[pin] {
		return true
	}
	for _, periode := range []int{1, 2, 3} {
		if periodique(pin, periode) {
			return true
		}
	}
	return suite(pin, 1) || suite(pin, 9)
}

func periodique(pin string, periode int) bool {
	if len(pin) <= periode {
		return false
	}
	for i := periode; i < len(pin); i++ {
		if pin[i] != pin[i-periode] {
			return false
		}
	}
	return true
}

// suite says whether each digit is the previous one plus pas, modulo 10.
func suite(pin string, pas byte) bool {
	if len(pin) < 2 {
		return false
	}
	for i := 1; i < len(pin); i++ {
		if (pin[i-1]-'0'+pas)%10 != pin[i]-'0' {
			return false
		}
	}
	return true
}

// Generer draws a PIN of 8 uniform digits, never Trivial.
func Generer() (string, error) {
	const n = 100000000
	const plafond = (1 << 32) / n * n // modulo bias rejection
	var b [4]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		v := binary.BigEndian.Uint32(b[:])
		if uint64(v) >= plafond {
			continue
		}
		pin := fmt.Sprintf("%0*d", longueurTiree, v%n)
		if !Trivial(pin) {
			return pin, nil
		}
	}
}

// Empreinte returns the 32-byte hash of pin according to p.
func Empreinte(pin string, p Parametres) ([]byte, error) {
	if !Valide(pin) {
		return nil, ErrFormat
	}
	if p.Algo != AlgoArgon2id {
		return nil, fmt.Errorf("pin: algorithme %q inconnu", p.Algo)
	}
	if len(p.Sel) == 0 || p.Memoire == 0 || p.Temps == 0 || p.Parallele == 0 {
		return nil, errors.New("pin: paramètres incomplets")
	}
	return argon2.IDKey([]byte(pin), p.Sel, p.Temps, p.Memoire, p.Parallele, tailleSortie), nil
}

// Egal compares two hashes in constant time.
func Egal(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

// TailleCleBoitier is the size of a box's own key.
const TailleCleBoitier = 32

// Envelopper returns hash e bound to a box's key cle (HMAC-SHA256): the
// hub sends each box its own hashes, and the box only verifies a PIN with
// its key, kept apart (E1 of the v1 audit). Without the key, the wrapped
// hash allows no search for the PIN; copied onto another box, it is
// worthless there.
func Envelopper(cle, e []byte) []byte {
	h := hmac.New(sha256.New, cle)
	h.Write(e)
	return h.Sum(nil)
}
