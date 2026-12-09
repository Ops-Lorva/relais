package fido

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"

	"github.com/fxamacker/cbor/v2"
)

// Fausse est une clé de sécurité logicielle, pour les tests : elle parle
// CTAPHID et signe pour les clés d'accès qu'elle porte. Touchee : elle
// répond tout de suite à une demande au toucher ; sinon elle fait
// patienter. RP : le nom de hub pour lequel elle répond.
type Fausse struct {
	RP      string
	Touchee bool
	cles    map[string]*ecdsa.PrivateKey
}

type fermeture func() error

func (c fermeture) Close() error { return c() }

type tuyau struct {
	io.Reader
	io.Writer
	io.Closer
}

// NouvelleFausse rend une fausse clé pour le hub rp et l'appareil par
// lequel lui parler ; fermer l'appareil l'arrête.
func NouvelleFausse(rp string, touchee bool) (*Fausse, Appareil) {
	versCle, deHote := io.Pipe()
	versHote, deCle := io.Pipe()
	f := &Fausse{RP: rp, Touchee: touchee, cles: map[string]*ecdsa.PrivateKey{}}
	go f.servir(versCle, deCle)
	return f, tuyau{versHote, deHote, fermeture(func() error { deHote.Close(); return versHote.Close() })}
}

// Ajouter crée une clé d'accès sur la fausse clé ; rend ce que le hub en
// garde.
func (f *Fausse) Ajouter(id string) Cle {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	f.cles[id] = k
	pub, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: k.X.FillBytes(make([]byte, 32)), -3: k.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		panic(err)
	}
	return Cle{ID: []byte(id), Publique: pub}
}

func (f *Fausse) servir(r io.Reader, w io.Writer) {
	c := &canal{a: tuyau{r, w, fermeture(func() error { return nil })}}
	p := make([]byte, tailleRapport)
	for {
		if _, err := io.ReadFull(r, p); err != nil {
			return
		}
		cid, cmd := binary.BigEndian.Uint32(p), p[4]
		taille := int(binary.BigEndian.Uint16(p[5:]))
		donnees := append([]byte(nil), p[7:min(tailleRapport, 7+taille)]...)
		for len(donnees) < taille {
			if _, err := io.ReadFull(r, p); err != nil {
				return
			}
			donnees = append(donnees, p[5:min(tailleRapport, 5+taille-len(donnees))]...)
		}
		c.id = cid
		switch cmd {
		case cmdInit:
			c.envoyer(cmdInit, append(append([]byte(nil), donnees...), 0, 0, 0, 7, 2, 5, 4, 3, 0))
		case cmdAnnuler:
			// Une vraie clé abandonne la demande en cours.
			c.envoyer(cmdCBOR, []byte{0x2D})
		case cmdCBOR:
			var q struct {
				RP    string `cbor:"1,keyasint"`
				Defi  []byte `cbor:"2,keyasint"`
				Liste []struct {
					ID   []byte `cbor:"id"`
					Type string `cbor:"type"`
				} `cbor:"3,keyasint"`
				Options map[string]bool `cbor:"5,keyasint"`
			}
			if len(donnees) < 2 || donnees[0] != ctapGetAssertion || cbor.Unmarshal(donnees[1:], &q) != nil || len(q.Liste) != 1 {
				c.envoyer(cmdCBOR, []byte{0x12})
				continue
			}
			k, ok := f.cles[string(q.Liste[0].ID)]
			if !ok || q.RP != f.RP {
				c.envoyer(cmdCBOR, []byte{ctapSansIdentifiants})
				continue
			}
			toucher := true
			if v, ok := q.Options["up"]; ok {
				toucher = v
			}
			if toucher && !f.Touchee {
				// Fait patienter, comme une clé qui clignote.
				c.envoyer(cmdPatienter, []byte{2})
				continue
			}
			h := sha256.Sum256([]byte(q.RP))
			auth := append(h[:], 0, 0, 0, 0, 9)
			if toucher {
				auth[32] = 1
			}
			somme := sha256.Sum256(append(append([]byte(nil), auth...), q.Defi...))
			sig, _ := ecdsa.SignASN1(rand.Reader, k, somme[:])
			rep, _ := cbor.Marshal(map[int]any{1: map[string]any{"id": q.Liste[0].ID, "type": "public-key"}, 2: auth, 3: sig})
			c.envoyer(cmdCBOR, append([]byte{ctapOK}, rep...))
		}
	}
}
