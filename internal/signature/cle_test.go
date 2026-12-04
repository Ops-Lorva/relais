package signature

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const phraseTest = "correct cheval pile agrafe"

// Vecteur calculé hors de Go (Python, argon2-cffi et cryptography) :
// graine 00 01 … 1f, sel 64…73, nonce c8…d3, kdf en données associées.
const (
	vecteurKdf  = "argon2id$m=65536,t=3,p=4$ZGVmZ2hpamtsbW5vcHFycw=="
	vecteurBlob = "yMnKy8zNzs/Q0dLTKmTvyoZSpqUZwdiSwVhe3QylyGI7JyhATX2QJXa2UkGxM11RqGBXT4mZBSSU3NvG"
)

func TestDechiffrerVecteur(t *testing.T) {
	blob, _ := base64.StdEncoding.DecodeString(vecteurBlob)
	priv, err := Dechiffrer(blob, vecteurKdf, phraseTest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(priv.Seed(), graineVecteur()) {
		t.Errorf("graine %x", priv.Seed())
	}
}

func TestChiffrerAllerRetour(t *testing.T) {
	_, priv, _ := Generer()
	blob, kdf, err := Chiffrer(priv, phraseTest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(kdf, "argon2id$m=65536,t=3,p=") {
		t.Errorf("kdf %q", kdf)
	}
	ouverte, err := Dechiffrer(blob, kdf, phraseTest)
	if err != nil {
		t.Fatal(err)
	}
	if !priv.Equal(ouverte) {
		t.Error("clé rouverte différente")
	}
	blob2, kdf2, _ := Chiffrer(priv, phraseTest)
	if kdf2 == kdf || bytes.Equal(blob2, blob) {
		t.Error("sel ou nonce réutilisé")
	}
}

// TestPhraseFausse : une phrase fausse, même d'un caractère, n'ouvre
// rien et ne rend aucune clé.
func TestPhraseFausse(t *testing.T) {
	_, priv, _ := Generer()
	blob, kdf, _ := Chiffrer(priv, phraseTest)
	for _, p := range []string{"", "correct cheval pile agrafE", phraseTest + " ", "autre phrase longue"} {
		k, err := Dechiffrer(blob, kdf, p)
		if !errors.Is(err, ErrPhraseFausse) || k != nil {
			t.Errorf("phrase %q : %v, %v", p, k, err)
		}
	}
}

func TestPhraseCourte(t *testing.T) {
	_, priv, _ := Generer()
	// 11 caractères, dont des accents : on compte des caractères, pas des octets.
	if _, _, err := Chiffrer(priv, "éééééééééé1"); !errors.Is(err, ErrPhraseCourte) {
		t.Errorf("11 caractères : %v", err)
	}
	if _, _, err := Chiffrer(priv, "éééééééééé12"); err != nil {
		t.Errorf("12 caractères : %v", err)
	}
}

// TestBlobAltere : blob, sel ou paramètres modifiés → refus, et des
// paramètres hors de ceux du contrat ne sont jamais calculés.
func TestBlobAltere(t *testing.T) {
	blob, _ := base64.StdEncoding.DecodeString(vecteurBlob)
	for i := 0; i < len(blob); i += 7 {
		b := bytes.Clone(blob)
		b[i] ^= 0x01
		if _, err := Dechiffrer(b, vecteurKdf, phraseTest); err == nil {
			t.Fatalf("blob altéré à l'octet %d accepté", i)
		}
	}
	for _, kdf := range []string{
		"",
		"argon2id$m=65536,t=3,p=4$ZGVmZ2hpamtsbW5vcHFycg==", // autre sel
		"argon2id$m=65536,t=3,p=3$ZGVmZ2hpamtsbW5vcHFycw==",
		"argon2id$m=65536,t=2,p=4$ZGVmZ2hpamtsbW5vcHFycw==",
		"argon2id$m=4194304,t=3,p=4$ZGVmZ2hpamtsbW5vcHFycw==",
		"argon2id$m=65536,t=3,p=255$ZGVmZ2hpamtsbW5vcHFycw==",
		"argon2i$m=65536,t=3,p=4$ZGVmZ2hpamtsbW5vcHFycw==",
		"argon2id$m=65536,t=3,p=4$",
	} {
		if _, err := Dechiffrer(blob, kdf, phraseTest); err == nil {
			t.Errorf("kdf %q accepté", kdf)
		}
	}
	if _, err := Dechiffrer(blob[:20], vecteurKdf, phraseTest); err == nil {
		t.Error("blob tronqué accepté")
	}
}

// TestClePriveeJamaisEnClair : ni la graine ni la clé privée, brutes,
// en hexadécimal ou en base64, ne figurent dans le blob ni dans le kdf.
func TestClePriveeJamaisEnClair(t *testing.T) {
	_, priv, _ := Generer()
	blob, kdf, err := Chiffrer(priv, phraseTest)
	if err != nil {
		t.Fatal(err)
	}
	tout := append(bytes.Clone(blob), kdf...)
	for _, secret := range [][]byte{priv.Seed(), priv, priv.Seed()[:16], priv.Seed()[16:]} {
		for _, forme := range [][]byte{
			secret,
			[]byte(hex.EncodeToString(secret)),
			[]byte(base64.StdEncoding.EncodeToString(secret)),
			[]byte(base64.RawStdEncoding.EncodeToString(secret)),
		} {
			if bytes.Contains(tout, forme) {
				t.Fatalf("clé privée en clair dans le blob ou le kdf")
			}
		}
	}
	if bytes.Contains(tout, []byte(phraseTest)) {
		t.Error("phrase de passe dans le blob")
	}
	if len(blob) != 12+ed25519.SeedSize+16 {
		t.Errorf("blob de %d octets", len(blob))
	}
}
