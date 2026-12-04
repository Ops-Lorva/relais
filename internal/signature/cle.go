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

// LongueurPhrase est la longueur minimale d'une phrase de passe, en
// caractères.
const LongueurPhrase = 12

// Paramètres argon2id du contrat : 64 Mio, t = 3. Le parallélisme est
// écrit dans le kdf ; à l'ouverture, seuls ces paramètres sont calculés.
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
	// ErrPhraseCourte : phrase de passe de moins de LongueurPhrase caractères.
	ErrPhraseCourte = errors.New("signature: phrase de passe trop courte (12 caractères au moins)")
	// ErrPhraseFausse : la phrase n'ouvre pas la clé (ou le blob est altéré).
	ErrPhraseFausse = errors.New("signature: phrase de passe fausse")
	// ErrKdf : paramètres de dérivation inconnus ou hors du contrat.
	ErrKdf = errors.New("signature: paramètres de dérivation refusés")
)

// Chiffrer scelle priv par phrase ; kdf décrit les paramètres
// (« argon2id$m=65536,t=3,p=<n>$<sel base64> »). Le blob est
// nonce (12 octets) puis la graine Ed25519 chiffrée par AES-256-GCM, kdf
// en données associées : seule la graine est scellée, jamais en clair.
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

// Dechiffrer ouvre un blob de Chiffrer ; ErrPhraseFausse si la phrase est
// fausse ou le blob altéré. L'appelant efface la clé rendue (clear) dès
// la signature faite.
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

// ouvrirAEAD dérive la clé AES de phrase et sel ; la clé dérivée et la
// copie de la phrase sont effacées avant le retour (le chiffreur garde
// sa propre expansion de clé, sans référence à elles).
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

// lireKdf relit « argon2id$m=65536,t=3,p=<n>$<sel> » ; m et t doivent
// être ceux du contrat, p borné : un kdf forgé ne fait rien calculer
// d'autre.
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
