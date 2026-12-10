package publication

import (
	"context"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// Signee is a payload signed by the active key. HorsLigne: pasted
// signature (relais-sign), not made by the hub.
type Signee struct {
	CleID, Signature string
	HorsLigne        bool
}

// SignerCharge signs charge with the active publishing key: the hub signs
// with its key, opened by the master key (or by passphrase for a
// passphrase-encrypted key) and erased as soon as the signature is done;
// or it verifies a pasted signature (offline key, or hub key signed with
// relais-sign). The caller requires an admin with recent elevation.
// ErrPasDeCle, ErrPhrase, ErrSignature; nothing is kept. Used by
// internal/majagent for the relais-agent-v1 payload.
func SignerCharge(ctx context.Context, d *app.Deps, charge []byte, phrase, collee string) (Signee, error) {
	cle, err := CleActive(ctx, d)
	if err != nil {
		return Signee{}, err
	}
	s := Signee{CleID: cle.ID, Signature: strings.TrimSpace(collee)}
	s.HorsLigne = s.Signature != ""
	if !s.HorsLigne {
		if cle.HorsLigne {
			return Signee{}, ErrSignature
		}
		if s.Signature, err = signerAvec(ctx, d, cle.ID, phrase, charge); err != nil {
			return Signee{}, err
		}
	}
	if !signature.Verifier(cle.Publique, charge, s.Signature) {
		return Signee{}, ErrSignature
	}
	return s, nil
}
