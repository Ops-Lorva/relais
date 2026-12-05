package sauvegardes

// Scellement d'une archive par mot de passe : ZIP chiffré WinZip AES
// (AE-2), AES-256, jamais ZipCrypto. ZipCrypto se lit partout et se casse
// en quelques secondes : le proposer ferait croire l'archive protégée.
// Le prix d'AES est qu'il ne s'ouvre ni avec l'explorateur de Windows ni
// avec le Finder (7-Zip, Keka, bsdtar) : l'interface le dit, et l'archive
// en clair reste celle du volume.
//
// Format d'une entrée (spécification WinZip « AES Encryption Information ») :
// méthode 99, bit 0 des drapeaux, CRC à zéro (AE-2), champ extra 0x9901
// (version 2, « AE », force 3 = AES-256, méthode réelle), puis sel de
// 16 octets, vérificateur de 2 octets, données compressées chiffrées en
// AES-CTR (compteur petit-boutiste qui part de 1) et 10 premiers octets
// d'un HMAC-SHA1 des données chiffrées. Clés : PBKDF2-HMAC-SHA1, 1000
// tours, 66 octets (chiffrement, authentification, vérificateur).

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

// tailles rend la taille de clé et de sel d'une force AES (1, 2, 3).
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

// deriverAES rend la clé de chiffrement, la clé d'authentification et le
// vérificateur d'un mot de passe.
func deriverAES(motDePasse string, sel []byte, tailleCle int) (chiffr, auth, verif []byte, err error) {
	k, err := pbkdf2.Key(sha1.New, motDePasse, sel, toursPBKDF2, 2*tailleCle+tailleVerif)
	if err != nil {
		return nil, nil, nil, err
	}
	return k[:tailleCle], k[tailleCle : 2*tailleCle], k[2*tailleCle:], nil
}

// ctrWinZip est l'AES-CTR de WinZip : compteur de 16 octets
// petit-boutiste, incrémenté avant chaque bloc (le premier vaut 1).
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

// extraAES rend le champ extra 0x9901 d'une entrée AES-256 AE-2.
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

// lireExtraAES rend la force et la méthode réelle d'une entrée AES.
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

// LongueurMinPhrase est la longueur minimale, en caractères, d'une phrase
// de passe de scellement (I3 de l'audit v1). Le format WinZip AES fixe la
// dérivation (PBKDF2-HMAC-SHA1, 1000 tours) : la renforcer rendrait
// l'archive illisible par 7-Zip, Keka ou bsdtar ; seule la longueur de la
// phrase protège. Une archive scellée avant, d'une phrase plus courte, se
// relit toujours.
const LongueurMinPhrase = 12

// ErrPhraseCourte : phrase de passe de moins de LongueurMinPhrase caractères.
var ErrPhraseCourte = errors.New("phrase de passe trop courte")

// Sceller réécrit l'archive source dans dest en chiffrant toutes ses
// entrées, manifeste compris, en AES-256 avec motDePasse, d'au moins
// LongueurMinPhrase caractères. L'archive source n'est pas modifiée ; les
// données déjà compressées sont reprises telles quelles, chiffrées en
// flux. Le mot de passe n'est gardé nulle part.
func Sceller(source string, dest io.Writer, motDePasse string) error {
	if utf8.RuneCountInString(motDePasse) < LongueurMinPhrase {
		return ErrPhraseCourte
	}
	return ecrireScellee(source, dest, motDePasse)
}

// ecrireScellee scelle sans contrôler la longueur de la phrase.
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
		CRC32:              0, // AE-2 : seul le HMAC authentifie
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

// ouvrirEntree ouvre une entrée en clair ou scellée en AES ; une entrée
// scellée sans mot de passe rend ErrMotDePasseRequis, avec un mauvais
// ErrMauvaisMotDePasse. Une entrée AES altérée rend une erreur à la fin
// de sa lecture, jamais une fin silencieuse.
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

// dechiffreur déchiffre les données d'une entrée AES et vérifie leur HMAC
// à la fin.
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

// lecteurAES décompresse, et vérifie le HMAC même si le décompresseur
// s'arrête avant d'avoir lu toutes les données.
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

// Inspecter lit le manifeste d'une archive, en clair ou scellée, sans rien
// extraire.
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
