package chiffrement

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// RLV1 format, shared by fields and files:
//
//	"RLV1" | key id (8) | wrapped object key (nonce 12 + 32 + tag 16)
//	| nonce prefix (7) | blocks
//
// Each block carries at most TailleBloc plaintext bytes, followed by the
// GCM tag. A block's nonce = prefix (7) || uint32 BE counter || 0x01 on
// the last block, 0x00 otherwise. An empty stream produces a single empty
// last block.

// TailleBloc is the maximum size of a stream's plaintext blocks.
const TailleBloc = 64 << 10

const (
	magique       = "RLV1"
	tailleID      = 8
	tailleNonce   = 12
	tailleTag     = 16
	tailleEnvelop = tailleNonce + TailleCle + tailleTag
	taillePrefixe = 7
	tailleEntete  = len(magique) + tailleID + tailleEnvelop + taillePrefixe
)

// errAltere signals a modified, truncated or malformed object.
var errAltere = errors.New("chiffrement: données altérées ou tronquées")

func nouveauGCM(cle []byte) (cipher.AEAD, error) {
	bloc, err := aes.NewCipher(cle)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloc)
}

// idCle returns the first 8 bytes of the SHA-256 of the master key.
func (t *Trousseau) idCle() []byte {
	h := sha256.Sum256(t.cle)
	return h[:tailleID]
}

// nonceBloc builds the nonce of block n.
func nonceBloc(nonce *[tailleNonce]byte, prefixe []byte, n uint32, dernier bool) {
	copy(nonce[:taillePrefixe], prefixe)
	binary.BigEndian.PutUint32(nonce[taillePrefixe:], n)
	nonce[tailleNonce-1] = 0
	if dernier {
		nonce[tailleNonce-1] = 1
	}
}

// ecrivain encrypts by blocks; it keeps at most one plaintext block in
// memory and only emits a full block once sure another one follows.
type ecrivain struct {
	w       io.Writer
	aead    cipher.AEAD
	prefixe []byte
	n       uint32
	clair   []byte // current block, capacity TailleBloc
	chiffre []byte // output buffer, capacity TailleBloc + tag
	err     error
	ferme   bool
}

func (t *Trousseau) nouvelEcrivain(w io.Writer) (*ecrivain, error) {
	cleObjet := make([]byte, TailleCle)
	if _, err := rand.Read(cleObjet); err != nil {
		return nil, err
	}
	maitre, err := nouveauGCM(t.cle)
	if err != nil {
		return nil, err
	}
	entete := make([]byte, 0, tailleEntete)
	entete = append(entete, magique...)
	entete = append(entete, t.idCle()...)
	aad := entete[:len(magique)+tailleID]
	nonce := make([]byte, tailleNonce)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	entete = append(entete, nonce...)
	entete = maitre.Seal(entete, nonce, cleObjet, aad)
	prefixe := make([]byte, taillePrefixe)
	if _, err := rand.Read(prefixe); err != nil {
		return nil, err
	}
	entete = append(entete, prefixe...)

	aead, err := nouveauGCM(cleObjet)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(entete); err != nil {
		return nil, err
	}
	return &ecrivain{
		w:       w,
		aead:    aead,
		prefixe: prefixe,
		clair:   make([]byte, 0, TailleBloc),
		chiffre: make([]byte, 0, TailleBloc+tailleTag),
	}, nil
}

func (e *ecrivain) emettre(dernier bool) error {
	if e.n == math.MaxUint32 && !dernier {
		return errors.New("chiffrement: flux trop long")
	}
	var nonce [tailleNonce]byte
	nonceBloc(&nonce, e.prefixe, e.n, dernier)
	e.chiffre = e.aead.Seal(e.chiffre[:0], nonce[:], e.clair, nil)
	if _, err := e.w.Write(e.chiffre); err != nil {
		return err
	}
	e.n++
	e.clair = e.clair[:0]
	return nil
}

func (e *ecrivain) Write(p []byte) (int, error) {
	if e.ferme {
		return 0, errors.New("chiffrement: écriture après Close")
	}
	if e.err != nil {
		return 0, e.err
	}
	ecrit := 0
	for len(p) > 0 {
		if len(e.clair) == TailleBloc {
			// More bytes follow: this full block is not the last.
			if e.err = e.emettre(false); e.err != nil {
				return ecrit, e.err
			}
		}
		n := min(TailleBloc-len(e.clair), len(p))
		e.clair = append(e.clair, p[:n]...)
		p = p[n:]
		ecrit += n
	}
	return ecrit, nil
}

func (e *ecrivain) Close() error {
	if e.ferme {
		return e.err
	}
	e.ferme = true
	if e.err != nil {
		return e.err
	}
	e.err = e.emettre(true)
	return e.err
}

// lecteur decrypts block by block; it only returns io.EOF after
// authenticating a block marked last and observing the end of the source.
type lecteur struct {
	r       *bufio.Reader
	aead    cipher.AEAD
	prefixe []byte
	n       uint32
	chiffre []byte
	tampon  []byte // decrypted plaintext block, capacity TailleBloc
	clair   []byte // rest of the current block to return, taken from tampon
	fini    bool
	err     error
}

func (t *Trousseau) nouveauLecteur(r io.Reader) (*lecteur, error) {
	entete := make([]byte, tailleEntete)
	if _, err := io.ReadFull(r, entete); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, errAltere
		}
		return nil, err
	}
	if string(entete[:len(magique)]) != magique {
		return nil, fmt.Errorf("chiffrement: format inconnu: %w", errAltere)
	}
	id := entete[len(magique) : len(magique)+tailleID]
	if subtle.ConstantTimeCompare(id, t.idCle()) != 1 {
		return nil, ErrMauvaiseCle
	}
	maitre, err := nouveauGCM(t.cle)
	if err != nil {
		return nil, err
	}
	enveloppe := entete[len(magique)+tailleID : len(magique)+tailleID+tailleEnvelop]
	cleObjet, err := maitre.Open(nil, enveloppe[:tailleNonce], enveloppe[tailleNonce:], entete[:len(magique)+tailleID])
	if err != nil {
		return nil, errAltere
	}
	aead, err := nouveauGCM(cleObjet)
	if err != nil {
		return nil, err
	}
	return &lecteur{
		r:       bufio.NewReaderSize(r, TailleBloc+tailleTag+1),
		aead:    aead,
		prefixe: entete[tailleEntete-taillePrefixe:],
		chiffre: make([]byte, TailleBloc+tailleTag),
		tampon:  make([]byte, 0, TailleBloc),
	}, nil
}

// bloc reads and authenticates the next block.
func (l *lecteur) bloc() error {
	n, err := io.ReadFull(l.r, l.chiffre)
	dernier := false
	switch {
	case err == io.EOF:
		// Nothing more while no last block has been read: truncated stream.
		return errAltere
	case err == io.ErrUnexpectedEOF:
		dernier = true
	case err != nil:
		return err
	default:
		if _, err := l.r.Peek(1); err == io.EOF {
			dernier = true
		} else if err != nil {
			return err
		}
	}
	if !dernier && l.n == math.MaxUint32 {
		return errAltere
	}
	var nonce [tailleNonce]byte
	nonceBloc(&nonce, l.prefixe, l.n, dernier)
	clair, err := l.aead.Open(l.tampon[:0], nonce[:], l.chiffre[:n], nil)
	if err != nil {
		return errAltere
	}
	l.clair = clair
	l.n++
	l.fini = dernier
	return nil
}

func (l *lecteur) Read(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	for len(l.clair) == 0 {
		if l.fini {
			return 0, io.EOF
		}
		if l.err = l.bloc(); l.err != nil {
			return 0, l.err
		}
	}
	n := copy(p, l.clair)
	l.clair = l.clair[n:]
	return n, nil
}

// TailleEntete is the size of an RLV1 header, the only part a change of
// master key rewrites.
const TailleEntete = tailleEntete

// EstScelle says whether b starts with a whole RLV1 header, whatever the
// key.
func EstScelle(b []byte) bool {
	return len(b) >= tailleEntete && string(b[:len(magique)]) == magique
}

// Possede says whether b starts with an RLV1 header sealed by t's key.
func (t *Trousseau) Possede(b []byte) bool {
	return EstScelle(b) && subtle.ConstantTimeCompare(b[len(magique):len(magique)+tailleID], t.idCle()) == 1
}

// Reemballer returns header entete (the first TailleEntete bytes of an
// object sealed by t) with its object key wrapped by nouveau's master key
// instead: the blocks that follow stay valid as they are. ErrMauvaiseCle
// if entete is not t's, errAltere if its envelope does not open.
func (t *Trousseau) Reemballer(entete []byte, nouveau *Trousseau) ([]byte, error) {
	if len(entete) != tailleEntete || !EstScelle(entete) {
		return nil, fmt.Errorf("chiffrement: en-tête: %w", errAltere)
	}
	if !t.Possede(entete) {
		return nil, ErrMauvaiseCle
	}
	ancien, err := nouveauGCM(t.cle)
	if err != nil {
		return nil, err
	}
	enveloppe := entete[len(magique)+tailleID : len(magique)+tailleID+tailleEnvelop]
	cleObjet, err := ancien.Open(nil, enveloppe[:tailleNonce], enveloppe[tailleNonce:], entete[:len(magique)+tailleID])
	if err != nil {
		return nil, errAltere
	}
	defer clear(cleObjet)
	maitre, err := nouveauGCM(nouveau.cle)
	if err != nil {
		return nil, err
	}
	sortie := make([]byte, 0, tailleEntete)
	sortie = append(sortie, magique...)
	sortie = append(sortie, nouveau.idCle()...)
	aad := sortie[:len(magique)+tailleID]
	nonce := make([]byte, tailleNonce)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sortie = append(sortie, nonce...)
	sortie = maitre.Seal(sortie, nonce, cleObjet, aad)
	return append(sortie, entete[tailleEntete-taillePrefixe:]...), nil
}
