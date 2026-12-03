// Package chiffrement chiffre en enveloppe : une clé AES-256-GCM par objet,
// elle-même chiffrée par la clé maîtresse. Un même format sert aux champs
// de la base et aux fichiers, ces derniers chiffrés par blocs de 64 Kio.
//
// Le format RLV1 et le découpage en blocs sont décrits dans flux.go.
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

// TailleCle est la taille de la clé maîtresse, en octets.
const TailleCle = 32

// ErrMauvaiseCle signale une clé maîtresse qui ne correspond pas aux données.
var ErrMauvaiseCle = errors.New("clé maîtresse incorrecte")

// texteTemoin est le clair scellé dans meta.temoin.
const texteTemoin = "relais-temoin"

// Trousseau porte la clé maîtresse.
type Trousseau struct {
	cle []byte
}

// NouveauTrousseau rend un trousseau pour une clé maîtresse de 32 octets.
func NouveauTrousseau(cle []byte) (*Trousseau, error) {
	if len(cle) != TailleCle {
		return nil, fmt.Errorf("chiffrement: clé maîtresse de %d octets, %d attendus", len(cle), TailleCle)
	}
	return &Trousseau{cle: append([]byte(nil), cle...)}, nil
}

// ChargerCle lit la clé maîtresse en base64 standard, depuis la valeur de
// RELAIS_MASTER_KEY ou depuis le fichier désigné par RELAIS_MASTER_KEY_FILE,
// et rend ses 32 octets avec sa source : "env" ou "fichier".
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

// Deriver rend une clé de 32 octets propre à usage, dérivée de la clé
// maîtresse par HKDF-SHA256 (info "relais/"+usage). Deux usages distincts
// donnent deux clés indépendantes ; la clé maîtresse n'en sort pas.
func (t *Trousseau) Deriver(usage string) []byte {
	k, err := hkdf.Key(sha256.New, t.cle, nil, "relais/"+usage, TailleCle)
	if err != nil {
		panic("chiffrement: HKDF : " + err.Error()) // impossible pour 32 octets
	}
	return k
}

// Sceller chiffre un petit objet en mémoire (champ de la base).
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

// Ouvrir déchiffre un objet scellé ; ErrMauvaiseCle si la clé ne correspond pas.
func (t *Trousseau) Ouvrir(scelle []byte) ([]byte, error) {
	r, err := t.Lecteur(bytes.NewReader(scelle))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// Ecrivain rend un écrivain qui chiffre en flux vers w ; Close écrit le
// dernier bloc et doit être appelé.
func (t *Trousseau) Ecrivain(w io.Writer) (io.WriteCloser, error) {
	e, err := t.nouvelEcrivain(w)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// Lecteur rend un lecteur qui déchiffre en flux depuis r ; un flux tronqué
// ou altéré rend une erreur, jamais une fin silencieuse.
func (t *Trousseau) Lecteur(r io.Reader) (io.Reader, error) {
	l, err := t.nouveauLecteur(r)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// Temoin rend le témoin à stocker dans meta.temoin.
func (t *Trousseau) Temoin() ([]byte, error) {
	return t.Sceller([]byte(texteTemoin))
}

// VerifierTemoin vérifie qu'un témoin a été produit avec cette clé ;
// ErrMauvaiseCle sinon.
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
