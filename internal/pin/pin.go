// Package pin tire, valide et condense les codes PIN des techniciens. Il est
// commun au hub, qui calcule l'empreinte, et à l'agent, qui la vérifie.
// Aucun PIN en clair ne sort de ce paquet autrement que par Generer.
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

// Algorithme et coûts par défaut de l'empreinte.
const (
	AlgoArgon2id = "argon2id"

	memoire      = 19456 // Kio
	temps        = 2
	parallele    = 1
	tailleSel    = 16
	tailleSortie = 32

	longueurTiree = 8
	longueurMin   = 6 // PIN existant, d'avant la règle des 8 chiffres
	longueurNeuf  = 8 // tout nouveau PIN (E1 de l'audit v1)
	longueurMax   = 12
)

// ErrFormat signale un PIN qui n'a pas 6 à 12 chiffres ASCII.
var ErrFormat = errors.New("pin: 6 à 12 chiffres attendus")

// Parametres décrivent le calcul d'une empreinte, sel compris.
type Parametres struct {
	Algo      string `json:"algo"`
	Sel       []byte `json:"sel"`
	Memoire   uint32 `json:"m"`
	Temps     uint32 `json:"t"`
	Parallele uint8  `json:"p"`
}

// Nouveaux rend les paramètres par défaut avec un sel aléatoire neuf, à
// tirer pour chaque nouveau PIN.
func Nouveaux() (Parametres, error) {
	sel := make([]byte, tailleSel)
	if _, err := rand.Read(sel); err != nil {
		return Parametres{}, err
	}
	return Parametres{Algo: AlgoArgon2id, Sel: sel, Memoire: memoire, Temps: temps, Parallele: parallele}, nil
}

// Valide dit si pin a 6 à 12 chiffres ASCII : la règle de vérification,
// qui accepte encore un PIN choisi avant la règle des 8 chiffres.
func Valide(pin string) bool {
	return chiffres(pin, longueurMin)
}

// ValideNouveau dit si pin a 8 à 12 chiffres ASCII : la règle d'un PIN
// tiré, choisi ou changé.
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

// courants sont des PIN fréquents qu'aucune autre règle n'attrape.
var courants = map[string]bool{
	"112233": true, "159753": true, "147258": true, "258369": true,
	"369258": true, "852456": true, "789456": true, "102030": true,
	"121314": true, "131415": true, "100200": true, "198520": true,
}

// Trivial dit si pin est trop facile à deviner : un seul chiffre répété,
// suite croissante ou décroissante (cyclique : 890123), motif répété de
// période 2 ou 3, ou PIN courant.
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

// suite dit si chaque chiffre vaut le précédent plus pas, modulo 10.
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

// Generer tire un PIN de 8 chiffres uniformes, jamais Trivial.
func Generer() (string, error) {
	const n = 100000000
	const plafond = (1 << 32) / n * n // rejet du biais modulo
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

// Empreinte rend l'empreinte de 32 octets de pin selon p.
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

// Egal compare deux empreintes en temps constant.
func Egal(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

// TailleCleBoitier est la taille de la clé propre à un boîtier.
const TailleCleBoitier = 32

// Envelopper rend l'empreinte e liée à la clé cle d'un boîtier
// (HMAC-SHA256) : le hub envoie à chaque boîtier ses propres empreintes,
// et le boîtier ne vérifie un PIN qu'avec sa clé, gardée à part (E1 de
// l'audit v1). Sans la clé, l'empreinte enveloppée ne permet aucune
// recherche du PIN ; copiée sur un autre boîtier, elle n'y vaut rien.
func Envelopper(cle, e []byte) []byte {
	h := hmac.New(sha256.New, cle)
	h.Write(e)
	return h.Sum(nil)
}
