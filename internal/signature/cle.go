package signature

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// LongueurPhrase is the minimum length of a passphrase, in characters.
const LongueurPhrase = 12

// argon2id parameters of the contract: 64 MiB, t = 3. The parallelism is
// written in the kdf; at opening, only these parameters are computed.
const (
	kdfMemoire   = 64 * 1024
	kdfTemps     = 3
	kdfParallele = 4
	kdfMaxPar    = 16
	tailleSel    = 16
	tailleNonce  = 12
	tailleCleAES = 32
	prefixeKdf   = "argon2id$"
)

var (
	// ErrPhraseCourte: passphrase shorter than LongueurPhrase characters.
	ErrPhraseCourte = errors.New("signature: phrase de passe trop courte (12 caractères au moins)")
	// ErrPhraseFausse: the passphrase does not open the key (or the blob is
	// altered).
	ErrPhraseFausse = errors.New("signature: phrase de passe fausse")
	// ErrKdf: unknown derivation parameters or outside the contract.
	ErrKdf = errors.New("signature: paramètres de dérivation refusés")
)

// Chiffrer seals priv by passphrase; kdf describes the parameters
// ("argon2id$m=65536,t=3,p=<n>$<sel base64>"). The blob is nonce (12
// bytes) then the Ed25519 seed encrypted by AES-256-GCM, kdf as
// associated data: only the seed is sealed, never in clear.
func Chiffrer(priv ed25519.PrivateKey, phrase string) (blob []byte, kdf string, err error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, "", errors.New("signature: clé privée invalide")
	}
	if utf8.RuneCountInString(phrase) < LongueurPhrase {
		return nil, "", ErrPhraseCourte
	}
	sel := make([]byte, tailleSel)
	nonce := make([]byte, tailleNonce, tailleNonce+ed25519.SeedSize+16)
	if _, err := rand.Read(sel); err != nil {
		return nil, "", err
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", err
	}
	kdf = fmt.Sprintf("%sm=%d,t=%d,p=%d$%s", prefixeKdf, kdfMemoire, kdfTemps, kdfParallele,
		base64.StdEncoding.EncodeToString(sel))
	aead, err := ouvrirAEAD(phrase, sel, kdfParallele)
	if err != nil {
		return nil, "", err
	}
	graine := priv.Seed()
	defer clear(graine)
	return aead.Seal(nonce, nonce, graine, []byte(kdf)), kdf, nil
}

// Dechiffrer opens a blob from Chiffrer; ErrPhraseFausse if the
// passphrase is wrong or the blob altered. The caller erases the returned
// key (clear) as soon as the signature is done.
func Dechiffrer(blob []byte, kdf, phrase string) (ed25519.PrivateKey, error) {
	sel, par, err := lireKdf(kdf)
	if err != nil {
		return nil, err
	}
	if len(blob) != tailleNonce+ed25519.SeedSize+16 {
		return nil, ErrPhraseFausse
	}
	aead, err := ouvrirAEAD(phrase, sel, par)
	if err != nil {
		return nil, err
	}
	graine, err := aead.Open(nil, blob[:tailleNonce], blob[tailleNonce:], []byte(kdf))
	if err != nil {
		return nil, ErrPhraseFausse
	}
	defer clear(graine)
	return ed25519.NewKeyFromSeed(graine), nil
}

// ouvrirAEAD derives the AES key from phrase and sel; the derived key and
// the copy of the passphrase are erased before returning (the cipher
// keeps its own key expansion, without reference to them).
func ouvrirAEAD(phrase string, sel []byte, par uint8) (cipher.AEAD, error) {
	p := []byte(phrase)
	cle := argon2.IDKey(p, sel, kdfTemps, kdfMemoire, par, tailleCleAES)
	clear(p)
	defer clear(cle)
	bloc, err := aes.NewCipher(cle)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloc)
}

// lireKdf rereads "argon2id$m=65536,t=3,p=<n>$<sel>"; m and t must be
// those of the contract, p bounded: a forged kdf makes nothing else be
// computed.
func lireKdf(kdf string) (sel []byte, par uint8, err error) {
	parties := strings.Split(kdf, "$")
	if len(parties) != 3 || parties[0]+"$" != prefixeKdf {
		return nil, 0, ErrKdf
	}
	reste, ok := strings.CutPrefix(parties[1], fmt.Sprintf("m=%d,t=%d,p=", kdfMemoire, kdfTemps))
	p, err := strconv.ParseUint(reste, 10, 8)
	if !ok || err != nil || p < 1 || p > kdfMaxPar || strconv.FormatUint(p, 10) != reste {
		return nil, 0, ErrKdf
	}
	sel, err = base64.StdEncoding.DecodeString(parties[2])
	if err != nil || len(sel) != tailleSel {
		return nil, 0, ErrKdf
	}
	return sel, uint8(p), nil
}
