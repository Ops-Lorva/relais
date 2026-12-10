package sauvegardes

// Sealing of an archive by password: WinZip AES encrypted ZIP (AE-2),
// AES-256, never ZipCrypto. ZipCrypto reads everywhere and breaks in a
// few seconds: offering it would make the archive look protected. The
// price of AES is that it opens neither with the Windows explorer nor
// with the Finder (7-Zip, Keka, bsdtar): the interface says so, and the
// archive in clear stays the volume's.
//
// Format of an entry (WinZip "AES Encryption Information" specification):
// method 99, bit 0 of the flags, CRC at zero (AE-2), extra field 0x9901
// (version 2, "AE", strength 3 = AES-256, real method), then 16-byte salt,
// 2-byte verifier, compressed data encrypted in AES-CTR (little-endian
// counter starting at 1) and the first 10 bytes of an HMAC-SHA1 of the
// encrypted data. Keys: PBKDF2-HMAC-SHA1, 1000 rounds, 66 bytes
// (encryption, authentication, verifier).

import (
	"archive/zip"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"unicode/utf8"
)

const (
	methodeAES    = 99
	idExtraAES    = 0x9901
	toursPBKDF2   = 1000
	tailleVerif   = 2
	tailleMAC     = 10
	versionAE2    = 2
	forceAES256   = 3
	drapeauChiffr = 0x1
	drapeauUTF8   = 0x800
)

// tailles returns the key and salt size of an AES strength (1, 2, 3).
func tailles(force byte) (cle, sel int, ok bool) {
	switch force {
	case 1:
		return 16, 8, true
	case 2:
		return 24, 12, true
	case 3:
		return 32, 16, true
	}
	return 0, 0, false
}

// deriverAES returns the encryption key, the authentication key and the
// verifier of a password.
func deriverAES(motDePasse string, sel []byte, tailleCle int) (chiffr, auth, verif []byte, err error) {
	k, err := pbkdf2.Key(sha1.New, motDePasse, sel, toursPBKDF2, 2*tailleCle+tailleVerif)
	if err != nil {
		return nil, nil, nil, err
	}
	return k[:tailleCle], k[tailleCle : 2*tailleCle], k[2*tailleCle:], nil
}

// ctrWinZip is WinZip's AES-CTR: 16-byte little-endian counter,
// incremented before each block (the first is 1).
type ctrWinZip struct {
	bloc     cipher.Block
	compteur [aes.BlockSize]byte
	flux     [aes.BlockSize]byte
	pos      int
}

func nouveauCTR(cle []byte) (*ctrWinZip, error) {
	b, err := aes.NewCipher(cle)
	if err != nil {
		return nil, err
	}
	return &ctrWinZip{bloc: b, pos: aes.BlockSize}, nil
}

func (c *ctrWinZip) XORKeyStream(dst, src []byte) {
	for i := range src {
		if c.pos == aes.BlockSize {
			for j := range c.compteur {
				c.compteur[j]++
				if c.compteur[j] != 0 {
					break
				}
			}
			c.bloc.Encrypt(c.flux[:], c.compteur[:])
			c.pos = 0
		}
		dst[i] = src[i] ^ c.flux[c.pos]
		c.pos++
	}
}

// extraAES returns the 0x9901 extra field of an AES-256 AE-2 entry.
func extraAES(methodeReelle uint16) []byte {
	b := make([]byte, 11)
	binary.LittleEndian.PutUint16(b[0:], idExtraAES)
	binary.LittleEndian.PutUint16(b[2:], 7)
	binary.LittleEndian.PutUint16(b[4:], versionAE2)
	b[6], b[7] = 'A', 'E'
	b[8] = forceAES256
	binary.LittleEndian.PutUint16(b[9:], methodeReelle)
	return b
}

// lireExtraAES returns the strength and the real method of an AES entry.
func lireExtraAES(extra []byte) (force byte, methode uint16, ok bool) {
	for len(extra) >= 4 {
		id := binary.LittleEndian.Uint16(extra)
		n := int(binary.LittleEndian.Uint16(extra[2:]))
		if 4+n > len(extra) {
			return 0, 0, false
		}
		if id == idExtraAES && n == 7 && extra[6] == 'A' && extra[7] == 'E' {
			return extra[8], binary.LittleEndian.Uint16(extra[9:]), true
		}
		extra = extra[4+n:]
	}
	return 0, 0, false
}

// LongueurMinPhrase is the minimum length, in characters, of a sealing
// passphrase (I3 of the v1 audit). The WinZip AES format fixes the
// derivation (PBKDF2-HMAC-SHA1, 1000 rounds): strengthening it would make
// the archive unreadable by 7-Zip, Keka or bsdtar; only the passphrase's
// length protects. An archive sealed before, with a shorter passphrase,
// still reads back.
const LongueurMinPhrase = 12

// ErrPhraseCourte: passphrase shorter than LongueurMinPhrase characters.
var ErrPhraseCourte = errors.New("phrase de passe trop courte")

// Sceller rewrites the source archive into dest encrypting all its
// entries, manifest included, in AES-256 with motDePasse, of at least
// LongueurMinPhrase characters. The source archive is not modified; the
// already compressed data are taken as they are, encrypted as a stream.
// The password is kept nowhere.
func Sceller(source string, dest io.Writer, motDePasse string) error {
	if utf8.RuneCountInString(motDePasse) < LongueurMinPhrase {
		return ErrPhraseCourte
	}
	return ecrireScellee(source, dest, motDePasse)
}

// ecrireScellee seals without checking the passphrase's length.
func ecrireScellee(source string, dest io.Writer, motDePasse string) error {
	if motDePasse == "" {
		return errors.New("mot de passe vide")
	}
	z, err := zip.OpenReader(source)
	if err != nil {
		return fmt.Errorf("%w : %v", ErrPasUneArchive, err)
	}
	defer z.Close()
	w := zip.NewWriter(dest)
	for _, f := range z.File {
		if err := scellerEntree(w, f, motDePasse); err != nil {
			return fmt.Errorf("%s : %w", f.Name, err)
		}
	}
	return w.Close()
}

func scellerEntree(w *zip.Writer, f *zip.File, motDePasse string) error {
	if f.Flags&drapeauChiffr != 0 || (f.Method != zip.Deflate && f.Method != zip.Store) {
		return ErrChiffrementInconnu
	}
	brut, err := f.OpenRaw()
	if err != nil {
		return err
	}
	_, tailleSel, _ := tailles(forceAES256)
	sel := make([]byte, tailleSel)
	rand.Read(sel)
	chiffr, auth, verif, err := deriverAES(motDePasse, sel, 32)
	if err != nil {
		return err
	}
	ctr, err := nouveauCTR(chiffr)
	if err != nil {
		return err
	}
	fh := &zip.FileHeader{
		Name:               f.Name,
		CreatorVersion:     f.CreatorVersion,
		ReaderVersion:      51,
		Flags:              drapeauChiffr | f.Flags&drapeauUTF8,
		Method:             methodeAES,
		ModifiedTime:       f.ModifiedTime,
		ModifiedDate:       f.ModifiedDate,
		CRC32:              0, // AE-2: only the HMAC authenticates
		CompressedSize64:   f.CompressedSize64 + uint64(tailleSel+tailleVerif+tailleMAC),
		UncompressedSize64: f.UncompressedSize64,
		Extra:              extraAES(f.Method),
		ExternalAttrs:      f.ExternalAttrs,
	}
	sortie, err := w.CreateRaw(fh)
	if err != nil {
		return err
	}
	if _, err := sortie.Write(append(sel, verif...)); err != nil {
		return err
	}
	mac := hmac.New(sha1.New, auth)
	tampon := make([]byte, 32<<10)
	for {
		n, err := brut.Read(tampon)
		if n > 0 {
			ctr.XORKeyStream(tampon[:n], tampon[:n])
			mac.Write(tampon[:n])
			if _, err := sortie.Write(tampon[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	_, err = sortie.Write(mac.Sum(nil)[:tailleMAC])
	return err
}

// ouvrirEntree opens an entry in clear or sealed in AES; a sealed entry
// without a password returns ErrMotDePasseRequis, with a wrong one
// ErrMauvaisMotDePasse. An altered AES entry returns an error at the end
// of its read, never a silent end.
func ouvrirEntree(f *zip.File, motDePasse string) (io.ReadCloser, error) {
	if f.Method != methodeAES {
		if f.Flags&drapeauChiffr != 0 {
			return nil, ErrChiffrementInconnu
		}
		return f.Open()
	}
	force, methode, ok := lireExtraAES(f.Extra)
	tailleCle, tailleSel, okForce := tailles(force)
	if !ok || !okForce || (methode != zip.Store && methode != zip.Deflate) {
		return nil, ErrChiffrementInconnu
	}
	if motDePasse == "" {
		return nil, ErrMotDePasseRequis
	}
	entete := uint64(tailleSel + tailleVerif + tailleMAC)
	if f.CompressedSize64 < entete {
		return nil, fmt.Errorf("%s : entrée AES tronquée", f.Name)
	}
	brut, err := f.OpenRaw()
	if err != nil {
		return nil, err
	}
	debut := make([]byte, tailleSel+tailleVerif)
	if _, err := io.ReadFull(brut, debut); err != nil {
		return nil, err
	}
	chiffr, auth, verif, err := deriverAES(motDePasse, debut[:tailleSel], tailleCle)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(verif, debut[tailleSel:]) != 1 {
		return nil, ErrMauvaisMotDePasse
	}
	ctr, err := nouveauCTR(chiffr)
	if err != nil {
		return nil, err
	}
	d := &dechiffreur{src: io.LimitReader(brut, int64(f.CompressedSize64-entete)), fin: brut,
		ctr: ctr, mac: hmac.New(sha1.New, auth), nom: f.Name}
	if methode == zip.Deflate {
		fl := flate.NewReader(d)
		return &lecteurAES{Reader: fl, fermer: fl.Close, d: d}, nil
	}
	return &lecteurAES{Reader: d, fermer: func() error { return nil }, d: d}, nil
}

// dechiffreur decrypts an AES entry's data and verifies their HMAC at the
// end.
type dechiffreur struct {
	src, fin io.Reader
	ctr      *ctrWinZip
	mac      hash.Hash
	nom      string
	verifie  bool
}

func (d *dechiffreur) Read(p []byte) (int, error) {
	n, err := d.src.Read(p)
	if n > 0 {
		d.mac.Write(p[:n])
		d.ctr.XORKeyStream(p[:n], p[:n])
	}
	if err == io.EOF {
		if errV := d.verifier(); errV != nil {
			return n, errV
		}
	}
	return n, err
}

func (d *dechiffreur) verifier() error {
	if d.verifie {
		return nil
	}
	attendu := make([]byte, tailleMAC)
	if _, err := io.ReadFull(d.fin, attendu); err != nil {
		return fmt.Errorf("%s : authentification AES absente : %w", d.nom, err)
	}
	if !hmac.Equal(attendu, d.mac.Sum(nil)[:tailleMAC]) {
		return fmt.Errorf("%s : authentification AES fausse (archive altérée)", d.nom)
	}
	d.verifie = true
	return nil
}

// lecteurAES decompresses, and verifies the HMAC even if the decompressor
// stops before having read all the data.
type lecteurAES struct {
	io.Reader
	fermer func() error
	d      *dechiffreur
}

func (l *lecteurAES) Read(p []byte) (int, error) {
	n, err := l.Reader.Read(p)
	if err == io.EOF && !l.d.verifie {
		if _, errC := io.Copy(io.Discard, l.d); errC != nil {
			return n, errC
		}
		if errV := l.d.verifier(); errV != nil {
			return n, errV
		}
	}
	return n, err
}

func (l *lecteurAES) Close() error { return l.fermer() }

// Inspecter reads an archive's manifest, in clear or sealed, without
// extracting anything.
func Inspecter(chemin, motDePasse string) (Manifeste, error) {
	z, err := zip.OpenReader(chemin)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifeste{}, err
		}
		return Manifeste{}, fmt.Errorf("%w : %v", ErrPasUneArchive, err)
	}
	defer z.Close()
	return lireManifeste(&z.Reader, motDePasse)
}
