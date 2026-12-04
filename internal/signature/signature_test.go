package signature

import "testing"

// TestChargesContrat fige les charges canoniques de docs/protocole-agent.md.
func TestChargesContrat(t *testing.T) {
	h := []byte{0xab, 0x01}
	for got, attendu := range map[string]string{
		string(ChargeScript("diagnostic", "1.0.0", h)): "relais-script-v1\ndiagnostic\n1.0.0\nab01\n",
		string(ChargeAgent("0.5.0", "arm64", h)):       "relais-agent-v1\n0.5.0\narm64\nab01\n",
		string(ChargeCle("0123456789abcdef", "cHVi")):  "relais-cle-v1\n0123456789abcdef\ncHVi\n",
	} {
		if got != attendu {
			t.Errorf("%q, %q attendu", got, attendu)
		}
	}
	if Verifier("cHVi", []byte("x"), "c2ln") {
		t.Error("bouchon : une signature acceptée")
	}
}
