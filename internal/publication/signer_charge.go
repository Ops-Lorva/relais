package publication

import (
	"context"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// Signee est une charge signée par la clé active. HorsLigne : signature
// collée (relais-sign), pas ouverte par phrase sur le hub.
type Signee struct {
	CleID, Signature string
	HorsLigne        bool
}

// SignerCharge signe charge avec la clé de publication active : par sa
// phrase (clé du hub, effacée dès la signature faite), ou en vérifiant une
// signature collée (clé hors ligne, ou clé du hub signée avec relais-sign).
// ErrPasDeCle, ErrPhrase, ErrSignature ; rien n'est gardé. Utilisée par
// internal/majagent pour la charge relais-agent-v1.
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
		if s.Signature, err = signerAvec(ctx, d.DB, cle.ID, phrase, charge); err != nil {
			return Signee{}, err
		}
	}
	if !signature.Verifier(cle.Publique, charge, s.Signature) {
		return Signee{}, ErrSignature
	}
	return s, nil
}
