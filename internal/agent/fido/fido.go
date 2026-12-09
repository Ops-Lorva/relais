// Package fido parle à une clé de sécurité FIDO2 branchée sur le boîtier
// (CTAP2 sur USB HID, par /dev/hidraw) : il trouve, sans la toucher, celle
// des clés connues qu'elle porte, lui demande une signature au toucher,
// et vérifie cette signature contre la clé publique reçue du hub.
package fido

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/fxamacker/cbor/v2"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

// Cle est une clé de sécurité connue : l'identifiant de sa clé d'accès et
// sa clé publique (COSE), tels que le hub les a enregistrés.
type Cle struct {
	ID, Publique []byte
}

var (
	// ErrAbsente : aucune clé de sécurité n'est branchée.
	ErrAbsente = errors.New("fido: aucune clé de sécurité branchée")
	// ErrInconnue : la clé branchée ne porte aucune des clés connues.
	ErrInconnue = errors.New("fido: clé de sécurité inconnue")
	// ErrSignature : la clé a répondu, sa signature ne se vérifie pas.
	ErrSignature = errors.New("fido: signature refusée")
)

// Appareil est une clé branchée : des paquets HID de 64 octets.
type Appareil interface {
	io.ReadWriteCloser
}

// tailleRapport : taille d'un paquet HID d'une clé FIDO sur USB.
const tailleRapport = 64

// Commandes CTAPHID et codes CTAP2 utiles.
const (
	cmdCBOR      = 0x90
	cmdInit      = 0x86
	cmdAnnuler   = 0x91
	cmdPatienter = 0xBB
	cmdErreur    = 0xBF

	canalDiffusion = 0xFFFFFFFF

	ctapGetAssertion     = 0x02
	ctapOK               = 0x00
	ctapSansIdentifiants = 0x2E
)

// usageFIDO : la page d'usage 0xF1D0 dans un descripteur de rapport HID.
var usageFIDO = []byte{0x06, 0xD0, 0xF1}

// racineSys est /sys, remplaçable par les tests.
var racineSys = "/sys"

// Chemins rend les périphériques des clés de sécurité branchées
// (/dev/hidrawN dont le descripteur annonce l'usage FIDO).
func Chemins() []string {
	var l []string
	d, _ := filepath.Glob(filepath.Join(racineSys, "class/hidraw/hidraw*/device/report_descriptor"))
	for _, f := range d {
		b, err := os.ReadFile(f)
		if err != nil || !bytes.Contains(b, usageFIDO) {
			continue
		}
		l = append(l, "/dev/"+filepath.Base(filepath.Dir(filepath.Dir(f))))
	}
	return l
}

// Branchee dit si une clé de sécurité est branchée.
func Branchee() bool { return len(Chemins()) > 0 }

// hidraw est une clé ouverte par /dev/hidrawN : l'écriture y porte le
// numéro de rapport (0) en tête.
type hidraw struct{ f *os.File }

func (h hidraw) Read(p []byte) (int, error) { return h.f.Read(p) }
func (h hidraw) Write(p []byte) (int, error) {
	n, err := h.f.Write(append([]byte{0}, p...))
	return max(0, n-1), err
}
func (h hidraw) Close() error { return h.f.Close() }

// Ouvrir ouvre la clé du périphérique chemin.
func Ouvrir(chemin string) (Appareil, error) {
	f, err := os.OpenFile(chemin, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return hidraw{f}, nil
}

// canal est un canal CTAPHID ouvert sur une clé.
type canal struct {
	a  Appareil
	id uint32
}

// envoyer découpe une commande en paquets.
func (c *canal) envoyer(cmd byte, donnees []byte) error {
	p := make([]byte, tailleRapport)
	binary.BigEndian.PutUint32(p, c.id)
	p[4] = cmd
	binary.BigEndian.PutUint16(p[5:], uint16(len(donnees)))
	n := copy(p[7:], donnees)
	if _, err := c.a.Write(p); err != nil {
		return err
	}
	for seq := byte(0); n < len(donnees); seq++ {
		p = make([]byte, tailleRapport)
		binary.BigEndian.PutUint32(p, c.id)
		p[4] = seq
		n += copy(p[5:], donnees[n:])
		if _, err := c.a.Write(p); err != nil {
			return err
		}
	}
	return nil
}

// recevoir lit la réponse à la commande cmd sur ce canal : les paquets
// des autres canaux et les « patientez » (la clé attend qu'on la touche)
// sont passés.
func (c *canal) recevoir(cmd byte) ([]byte, error) {
	p := make([]byte, tailleRapport)
	for {
		if _, err := io.ReadFull(c.a, p); err != nil {
			return nil, err
		}
		if binary.BigEndian.Uint32(p) != c.id || p[4]&0x80 == 0 || p[4] == cmdPatienter {
			continue
		}
		taille := int(binary.BigEndian.Uint16(p[5:]))
		if p[4] == cmdErreur {
			code := byte(0)
			if taille > 0 {
				code = p[7]
			}
			return nil, fmt.Errorf("fido: erreur de transport 0x%02x", code)
		}
		if p[4] != cmd {
			return nil, fmt.Errorf("fido: réponse 0x%02x inattendue", p[4])
		}
		donnees := append([]byte(nil), p[7:min(tailleRapport, 7+taille)]...)
		for seq := byte(0); len(donnees) < taille; seq++ {
			if _, err := io.ReadFull(c.a, p); err != nil {
				return nil, err
			}
			if binary.BigEndian.Uint32(p) != c.id {
				continue
			}
			if p[4] != seq {
				return nil, errors.New("fido: paquets dans le désordre")
			}
			donnees = append(donnees, p[5:min(tailleRapport, 5+taille-len(donnees))]...)
		}
		return donnees, nil
	}
}

// ouvrirCanal demande à la clé un canal propre.
func ouvrirCanal(a Appareil) (*canal, error) {
	alea := make([]byte, 8)
	if _, err := rand.Read(alea); err != nil {
		return nil, err
	}
	c := &canal{a: a, id: canalDiffusion}
	if err := c.envoyer(cmdInit, alea); err != nil {
		return nil, err
	}
	for {
		r, err := c.recevoir(cmdInit)
		if err != nil {
			return nil, err
		}
		// La réponse à un autre programme porte un autre aléa.
		if len(r) >= 12 && bytes.Equal(r[:8], alea) {
			return &canal{a: a, id: binary.BigEndian.Uint32(r[8:12])}, nil
		}
	}
}

var encodage = func() cbor.EncMode {
	m, err := cbor.CTAP2EncOptions().EncMode()
	if err != nil {
		panic(err)
	}
	return m
}()

// affirmation est la réponse de la clé à une demande de signature.
type affirmation struct {
	Donnees   []byte `cbor:"2,keyasint"`
	Signature []byte `cbor:"3,keyasint"`
}

// demander demande à la clé de signer defi avec la clé d'identifiant id ;
// sans toucher, la clé répond sans attendre qu'on la touche. trouve est
// faux si elle ne porte pas cette clé.
func (c *canal) demander(rp string, defi []byte, id []byte, toucher bool) (a affirmation, trouve bool, err error) {
	q := map[int]any{1: rp, 2: defi, 3: []map[string]any{{"type": "public-key", "id": id}}}
	if !toucher {
		q[5] = map[string]bool{"up": false}
	}
	b, err := encodage.Marshal(q)
	if err != nil {
		return a, false, err
	}
	if err := c.envoyer(cmdCBOR, append([]byte{ctapGetAssertion}, b...)); err != nil {
		return a, false, err
	}
	r, err := c.recevoir(cmdCBOR)
	if err != nil {
		return a, false, err
	}
	if len(r) == 0 {
		return a, false, errors.New("fido: réponse vide")
	}
	switch r[0] {
	case ctapOK:
	case ctapSansIdentifiants:
		return a, false, nil
	default:
		return a, false, fmt.Errorf("fido: la clé répond 0x%02x", r[0])
	}
	if err := cbor.Unmarshal(r[1:], &a); err != nil {
		return a, false, err
	}
	return a, true, nil
}

// verifier contrôle l'affirmation : elle vaut pour rp, la clé a été
// touchée, et la signature est celle de la clé publique.
func verifier(a affirmation, rp string, defi, publique []byte) error {
	if len(a.Donnees) < 37 {
		return ErrSignature
	}
	if h := sha256.Sum256([]byte(rp)); !bytes.Equal(a.Donnees[:32], h[:]) || a.Donnees[32]&0x01 == 0 {
		return ErrSignature
	}
	cle, err := webauthncose.ParsePublicKey(publique)
	if err != nil {
		return ErrSignature
	}
	if ok, err := webauthncose.VerifySignature(cle, append(append([]byte(nil), a.Donnees...), defi...), a.Signature); err != nil || !ok {
		return ErrSignature
	}
	return nil
}

// Affirmer cherche sur la clé a celle des clés connues qu'elle porte,
// lui demande une signature au toucher et la vérifie ; rend son rang dans
// cles. La fin de ctx annule l'attente du toucher et ferme a.
func Affirmer(ctx context.Context, a Appareil, rp string, cles []Cle) (int, error) {
	var une sync.Once
	fermer := func() { une.Do(func() { a.Close() }) }
	defer fermer()
	c, err := ouvrirCanal(a)
	if err != nil {
		return 0, err
	}
	fini := make(chan struct{})
	defer close(fini)
	go func() {
		select {
		case <-ctx.Done():
			c.envoyer(cmdAnnuler, nil)
			fermer()
		case <-fini:
		}
	}()
	echec := func(err error) (int, error) {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	defi := make([]byte, 32)
	if _, err := rand.Read(defi); err != nil {
		return 0, err
	}
	for k, x := range cles {
		if _, trouve, err := c.demander(rp, defi, x.ID, false); err != nil {
			return echec(err)
		} else if !trouve {
			continue
		}
		r, trouve, err := c.demander(rp, defi, x.ID, true)
		if err != nil {
			return echec(err)
		}
		if !trouve {
			return 0, ErrInconnue
		}
		return k, verifier(r, rp, defi, x.Publique)
	}
	return 0, ErrInconnue
}
