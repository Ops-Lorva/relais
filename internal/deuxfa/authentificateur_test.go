package deuxfa

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// authentificateur est un authentificateur WebAuthn logiciel ES256, pour
// les tests seulement : une seule passkey, attestation « none ».
type authentificateur struct {
	t          *testing.T
	cle        *ecdsa.PrivateKey
	id         []byte
	userHandle []byte
	origine    string // origine que le « navigateur » déclare
	compteur   uint32
}

func nouvelAuthentificateur(t *testing.T, origine string) *authentificateur {
	t.Helper()
	cle, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &authentificateur{t: t, cle: cle, id: id, origine: origine}
}

var b64 = base64.RawURLEncoding

// Drapeaux de authData : présence (UP), vérification (UV), données
// d'identifiant attestées (AT).
const (
	drapeauUP = 0x01
	drapeauUV = 0x04
	drapeauAT = 0x40
)

func (a *authentificateur) clientData(typ string, defi protocol.URLEncodedBase64) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": b64.EncodeToString(defi), "origin": a.origine, "crossOrigin": false})
	return b
}

func (a *authentificateur) authData(rpID string, drapeaux byte, attestees []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	b := append(h[:], drapeaux)
	b = binary.BigEndian.AppendUint32(b, a.compteur)
	return append(b, attestees...)
}

// creer répond aux options d'inscription (JSON de CommencerInscription).
func (a *authentificateur) creer(options []byte) []byte {
	a.t.Helper()
	var c protocol.CredentialCreation
	if err := json.Unmarshal(options, &c); err != nil {
		a.t.Fatal(err)
	}
	switch id := c.Response.User.ID.(type) {
	case string:
		a.userHandle, _ = b64.DecodeString(id)
	default:
		a.t.Fatalf("user.id %T", id)
	}
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1,
		-2: a.cle.PublicKey.X.FillBytes(make([]byte, 32)), -3: a.cle.PublicKey.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		a.t.Fatal(err)
	}
	attestees := make([]byte, 16) // AAGUID nul
	attestees = binary.BigEndian.AppendUint16(attestees, uint16(len(a.id)))
	attestees = append(append(attestees, a.id...), cose...)
	a.compteur++
	objet, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{},
		"authData": a.authData(c.Response.RelyingParty.ID, drapeauUP|drapeauUV|drapeauAT, attestees)})
	if err != nil {
		a.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", c.Response.Challenge)),
			"attestationObject": b64.EncodeToString(objet),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}

// signer répond aux options de connexion (JSON de CommencerConnexion).
func (a *authentificateur) signer(options []byte) []byte {
	a.t.Helper()
	var c protocol.CredentialAssertion
	if err := json.Unmarshal(options, &c); err != nil {
		a.t.Fatal(err)
	}
	a.compteur++
	ad := a.authData(c.Response.RelyingPartyID, drapeauUP|drapeauUV, nil)
	cd := a.clientData("webauthn.get", c.Response.Challenge)
	h := sha256.Sum256(cd)
	condense := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.cle, condense[:])
	if err != nil {
		a.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(ad),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(a.userHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}
