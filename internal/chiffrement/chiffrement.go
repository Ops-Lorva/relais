// Package chiffrement does envelope encryption: one AES-256-GCM key per
// object, itself encrypted by the master key. The same format serves for
// database fields and files, the latter encrypted in 64 KiB blocks.
//
// The RLV1 format and the block splitting are described in flux.go.
package chiffrement

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// TailleCle is the size of the master key, in bytes.
const TailleCle = 32

// ErrMauvaiseCle signals a master key that does not match the data.
var ErrMauvaiseCle = errors.New("clé maîtresse incorrecte")

// texteTemoin is the plaintext sealed in meta.temoin.
const texteTemoin = "relais-temoin"

// Trousseau carries the master key.
type Trousseau struct {
	cle []byte
}

// NouveauTrousseau returns a keyring for a 32-byte master key.
func NouveauTrousseau(cle []byte) (*Trousseau, error) {
	if len(cle) != TailleCle {
		return nil, fmt.Errorf("chiffrement: clé maîtresse de %d octets, %d attendus", len(cle), TailleCle)
	}
	return &Trousseau{cle: append([]byte(nil), cle...)}, nil
}

// ChargerCle reads the master key in standard base64, from the value of
// RELAIS_MASTER_KEY or from the file designated by RELAIS_MASTER_KEY_FILE,
// and returns its 32 bytes with its source: "env" or "fichier".
func ChargerCle(valeurEnv, cheminFichier string) ([]byte, string, error) {
	var brut, source string
	switch {
	case valeurEnv != "" && cheminFichier != "":
		return nil, "", errors.New("chiffrement: RELAIS_MASTER_KEY et RELAIS_MASTER_KEY_FILE sont exclusives, une seule doit être définie")
	case valeurEnv != "":
		brut, source = valeurEnv, "env"
	case cheminFichier != "":
		b, err := os.ReadFile(cheminFichier)
		if err != nil {
			return nil, "", fmt.Errorf("chiffrement: lecture de RELAIS_MASTER_KEY_FILE: %w", err)
		}
		brut, source = string(b), "fichier"
	default:
		return nil, "", errors.New("chiffrement: clé maîtresse absente, définir RELAIS_MASTER_KEY ou RELAIS_MASTER_KEY_FILE")
	}
	cle, err := base64.StdEncoding.DecodeString(strings.TrimSpace(brut))
	if err != nil {
		return nil, "", fmt.Errorf("chiffrement: clé maîtresse (%s) hors base64 standard", source)
	}
	if len(cle) != TailleCle {
		return nil, "", fmt.Errorf("chiffrement: clé maîtresse (%s) de %d octets, %d attendus", source, len(cle), TailleCle)
	}
	return cle, source, nil
}

// Deriver returns a 32-byte key specific to usage, derived from the
// master key by HKDF-SHA256 (info "relais/"+usage). Two distinct usages
// give two independent keys; the master key does not leave.
func (t *Trousseau) Deriver(usage string) []byte {
	k, err := hkdf.Key(sha256.New, t.cle, nil, "relais/"+usage, TailleCle)
	if err != nil {
		panic("chiffrement: HKDF : " + err.Error()) // impossible for 32 bytes
	}
	return k
}

// Sceller encrypts a small in-memory object (database field).
func (t *Trousseau) Sceller(clair []byte) ([]byte, error) {
	var sortie bytes.Buffer
	sortie.Grow(tailleEntete + len(clair) + (len(clair)/TailleBloc+1)*tailleTag)
	w, err := t.Ecrivain(&sortie)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(clair); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return sortie.Bytes(), nil
}

// Ouvrir decrypts a sealed object; ErrMauvaiseCle if the key does not match.
func (t *Trousseau) Ouvrir(scelle []byte) ([]byte, error) {
	r, err := t.Lecteur(bytes.NewReader(scelle))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// Ecrivain returns a writer that encrypts as a stream to w; Close writes
// the last block and must be called.
func (t *Trousseau) Ecrivain(w io.Writer) (io.WriteCloser, error) {
	e, err := t.nouvelEcrivain(w)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// Lecteur returns a reader that decrypts as a stream from r; a truncated
// or altered stream returns an error, never a silent end.
func (t *Trousseau) Lecteur(r io.Reader) (io.Reader, error) {
	l, err := t.nouveauLecteur(r)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// Temoin returns the check value to store in meta.temoin.
func (t *Trousseau) Temoin() ([]byte, error) {
	return t.Sceller([]byte(texteTemoin))
}

// VerifierTemoin checks that a check value was produced with this key;
// ErrMauvaiseCle otherwise.
func (t *Trousseau) VerifierTemoin(b []byte) error {
	clair, err := t.Ouvrir(b)
	if err != nil {
		return err
	}
	if string(clair) != texteTemoin {
		return fmt.Errorf("chiffrement: témoin inattendu: %w", errAltere)
	}
	return nil
}
