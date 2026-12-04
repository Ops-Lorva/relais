package signature

import (
	"bytes"
	"crypto/sha256"
	"testing"
)

// TestChargesDistinctes : les trois types de charge ne se recouvrent
// jamais, même avec des champs choisis pour se ressembler.
func TestChargesDistinctes(t *testing.T) {
	h := sha256.Sum256([]byte("archive"))
	charges := [][]byte{
		ChargeScript("0.5.1", "arm64", h[:]),
		ChargeAgent("0.5.1", "arm64", h[:]),
		ChargeCle("0.5.1", "arm64"),
		ChargeScript("diagnostic", "1.0.0", h[:]),
		ChargeScript("diagnostic", "1.0.1", h[:]),
		ChargeScript("diagnostic2", "1.0.0", h[:]),
		ChargeAgent("0.5.1", "amd64", h[:]),
	}
	for i := range charges {
		for j := range charges {
			if i != j && bytes.Equal(charges[i], charges[j]) {
				t.Errorf("charges %d et %d identiques : %q", i, j, charges[i])
			}
		}
	}
}
