package fido

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const rp = "relais.example.test"

func TestAffirmer(t *testing.T) {
	ctx := context.Background()
	f, a := NouvelleFausse(rp, true)
	// A long identifier: the request and the response span several packets.
	lea := f.Ajouter(string(bytes.Repeat([]byte("L"), 96)))
	autre := Cle{ID: []byte("pas-sur-cette-cle"), Publique: lea.Publique}
	k, err := Affirmer(ctx, a, rp, []Cle{autre, lea})
	if err != nil || k != 1 {
		t.Fatalf("clé connue : %d %v", k, err)
	}

	// A key that carries none of the known keys.
	_, a = NouvelleFausse(rp, true)
	if _, err := Affirmer(ctx, a, rp, []Cle{autre, lea}); !errors.Is(err, ErrInconnue) {
		t.Errorf("clé inconnue : %v", err)
	}

	// The right credential, but another public key on the hub side.
	f, a = NouvelleFausse(rp, true)
	vraie := f.Ajouter("lea")
	f2, _ := NouvelleFausse(rp, true)
	fausse := f2.Ajouter("lea")
	if _, err := Affirmer(ctx, a, rp, []Cle{{ID: vraie.ID, Publique: fausse.Publique}}); !errors.Is(err, ErrSignature) {
		t.Errorf("mauvaise clé publique : %v", err)
	}

	// Another hub name: the key does not answer for it.
	f, a = NouvelleFausse(rp, true)
	vraie = f.Ajouter("lea")
	if _, err := Affirmer(ctx, a, "autre.example.test", []Cle{vraie}); !errors.Is(err, ErrInconnue) {
		t.Errorf("autre hub : %v", err)
	}
}

// TestAffirmerSansToucher: nobody touches the key; the end of the delay
// cancels the request.
func TestAffirmerSansToucher(t *testing.T) {
	f, a := NouvelleFausse(rp, false)
	lea := f.Ajouter("lea")
	ctx, annuler := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer annuler()
	if _, err := Affirmer(ctx, a, rp, []Cle{lea}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("sans toucher : %v", err)
	}
}

func TestChemins(t *testing.T) {
	racineSys = t.TempDir()
	t.Cleanup(func() { racineSys = "/sys" })
	for nom, descripteur := range map[string][]byte{
		"hidraw0": {0x05, 0x01, 0x09, 0x06, 0xA1, 0x01},       // keyboard
		"hidraw3": {0x06, 0xD0, 0xF1, 0x09, 0x01, 0xA1, 0x01}, // security key
	} {
		d := filepath.Join(racineSys, "class/hidraw", nom, "device")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "report_descriptor"), descripteur, 0o644)
	}
	if l := Chemins(); len(l) != 1 || l[0] != "/dev/hidraw3" || !Branchee() {
		t.Errorf("chemins : %v", l)
	}
}
