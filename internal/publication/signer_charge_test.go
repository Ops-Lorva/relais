package publication

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestSignerCharge: the hub's active key signs any payload, without a
// passphrase; a pasted signature is only returned if it verifies the
// payload with the active key.
func TestSignerCharge(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	h := sha256.Sum256([]byte("paquet"))
	charge := signature.ChargeAgent("0.5.1", "arm64", h[:])
	if _, err := SignerCharge(ctx, b.d, charge, "", ""); !errors.Is(err, ErrPasDeCle) {
		t.Fatalf("sans clé : %v", err)
	}
	c := b.creerCleHub()
	s, err := SignerCharge(ctx, b.d, charge, "", "")
	if err != nil || s.CleID != c.ID || s.HorsLigne || !signature.Verifier(c.Publique, charge, s.Signature) {
		t.Fatalf("signature par le hub : %+v, %v", s, err)
	}
	collee, err := SignerCharge(ctx, b.d, charge, "", " "+s.Signature+"\n")
	if err != nil || !collee.HorsLigne || collee.Signature != s.Signature {
		t.Errorf("signature collée : %+v, %v", collee, err)
	}
	autre := signature.ChargeAgent("0.5.1", "amd64", h[:])
	if _, err := SignerCharge(ctx, b.d, autre, "", s.Signature); !errors.Is(err, ErrSignature) {
		t.Errorf("signature d'une autre charge : %v", err)
	}
}

// TestSignerChargeClePhrase: a passphrase-encrypted key signs through its
// passphrase; a wrong passphrase signs nothing.
func TestSignerChargeClePhrase(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	c, _ := b.creerClePhrase()
	charge := []byte("relais-agent-v1\n0.5.1\narmhf\n00\n")
	s, err := SignerCharge(ctx, b.d, charge, phraseEssai, "")
	if err != nil || s.CleID != c.ID || s.HorsLigne || !signature.Verifier(c.Publique, charge, s.Signature) {
		t.Fatalf("signature par phrase : %+v, %v", s, err)
	}
	for _, phrase := range []string{"", "phrase de passe fausse"} {
		if _, err := SignerCharge(ctx, b.d, charge, phrase, ""); !errors.Is(err, ErrPhrase) {
			t.Errorf("phrase %q : %v", phrase, err)
		}
	}
}

// TestSignerChargeHorsLigne: an offline key has nothing to open by
// passphrase; only a pasted signature will do.
func TestSignerChargeHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	id, publique, priv := cleHorsLigne(t)
	if _, err := declarerCle(ctx, b.d, admin, publique); err != nil {
		t.Fatal(err)
	}
	charge := []byte("relais-agent-v1\n0.5.1\narmhf\n00\n")
	if _, err := SignerCharge(ctx, b.d, charge, phraseEssai, ""); !errors.Is(err, ErrSignature) {
		t.Errorf("phrase sur clé hors ligne : %v", err)
	}
	s, err := SignerCharge(ctx, b.d, charge, "", signature.Signer(priv, charge))
	if err != nil || s.CleID != id || !s.HorsLigne {
		t.Errorf("signature collée : %+v, %v", s, err)
	}
}
