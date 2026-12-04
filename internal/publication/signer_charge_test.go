package publication

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestSignerCharge : la clé active du hub signe une charge quelconque,
// sans phrase ; une signature collée n'est rendue que si elle vérifie la
// charge avec la clé active.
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

// TestSignerChargeClePhrase : une clé chiffrée par phrase signe par sa
// phrase ; une phrase fausse ne signe rien.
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

// TestSignerChargeHorsLigne : une clé hors ligne n'a rien à ouvrir par
// phrase ; seule une signature collée convient.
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
