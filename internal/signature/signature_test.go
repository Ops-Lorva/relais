package signature

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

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
		t.Error("clé et signature de mauvaise taille acceptées")
	}
}

// Vecteurs calculés hors de Go (Python, paquet cryptography 49) : graine
// 00 01 … 1f, empreinte SHA-256 de "archive". Le hub et l'agent doivent
// tous deux les retrouver ; un écart casse la compatibilité du parc.
const (
	vecteurPublique = "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg="
	vecteurID       = "56475aa75463474c"
	vecteurScript   = "IZ+07XJkfktUyDWYy+wl1dGBc8J46uwb1jU4JuguOW30piuyZo3N5g+LQ3dT0kEHVqzfyaD4iYZUUnRgSjadAA=="
	vecteurAgent    = "H1vh8ud+g3waD3UJ2WOEvJ+VszX/U5QmovBFBqBtYgdJfEop+01UuavGHYepH9LWDAdeBsL2jSakBnYAFMJjCw=="
	vecteurCle      = "bcM+N3IHR+RP0eykFa17xqDtN5OLm1ulUnwpmeIMJsPJ2KfyCfUXyldvkrV4Ucz4wtPjZ/F5doKZ7mmpFeipAg=="
)

func graineVecteur() []byte {
	g := make([]byte, ed25519.SeedSize)
	for i := range g {
		g[i] = byte(i)
	}
	return g
}

func TestVecteursFixes(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(graineVecteur())
	pub := priv.Public().(ed25519.PublicKey)
	if got := base64.StdEncoding.EncodeToString(pub); got != vecteurPublique {
		t.Fatalf("publique %s, %s attendue", got, vecteurPublique)
	}
	if got := ID(pub); got != vecteurID {
		t.Errorf("ID %s, %s attendu", got, vecteurID)
	}
	h := sha256.Sum256([]byte("archive"))
	for _, c := range []struct {
		nom    string
		charge []byte
		sig    string
	}{
		{"script", ChargeScript("diagnostic", "1.2.0", h[:]), vecteurScript},
		{"agent", ChargeAgent("0.5.1", "arm64", h[:]), vecteurAgent},
		{"cle", ChargeCle(vecteurID, vecteurPublique), vecteurCle},
	} {
		if got := Signer(priv, c.charge); got != c.sig {
			t.Errorf("%s : signature %s, %s attendue", c.nom, got, c.sig)
		}
		if !Verifier(vecteurPublique, c.charge, c.sig) {
			t.Errorf("%s : vecteur refusé", c.nom)
		}
	}
}

// TestRFC8032 : premier vecteur de la RFC 8032 (§ 7.1, message vide),
// Ed25519 pur et non Ed25519ph.
func TestRFC8032(t *testing.T) {
	d := func(s string) []byte { b, _ := hex.DecodeString(s); return b }
	priv := ed25519.NewKeyFromSeed(d("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"))
	pub := base64.StdEncoding.EncodeToString(d("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"))
	sig := base64.StdEncoding.EncodeToString(d("e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b"))
	if got := Signer(priv, nil); got != sig {
		t.Errorf("signature %s, %s attendue", got, sig)
	}
	if !Verifier(pub, []byte{}, sig) {
		t.Error("vecteur RFC 8032 refusé")
	}
}

func TestGenerer(t *testing.T) {
	pub, priv, err := Generer()
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, _ := Generer()
	if bytes.Equal(pub, pub2) {
		t.Error("deux clés identiques")
	}
	if id := ID(pub); len(id) != 16 || strings.Trim(id, "0123456789abcdef") != "" {
		t.Errorf("ID %q : 16 hex minuscules attendus", id)
	}
	c := ChargeScript("diagnostic", "1.0.0", make([]byte, 32))
	if !Verifier(base64.StdEncoding.EncodeToString(pub), c, Signer(priv, c)) {
		t.Error("signature d'une clé générée refusée")
	}
}

// TestScriptAltere : un octet de l'archive change, la signature ne vaut
// plus ; une signature d'une autre clé ne vaut pas.
func TestScriptAltere(t *testing.T) {
	pub, priv, _ := Generer()
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	zip := []byte("PK\x03\x04 contenu de l'archive")
	h := sha256.Sum256(zip)
	sig := Signer(priv, ChargeScript("diagnostic", "1.0.0", h[:]))
	if !Verifier(pubB64, ChargeScript("diagnostic", "1.0.0", h[:]), sig) {
		t.Fatal("archive intacte refusée")
	}
	for i := range zip {
		altere := bytes.Clone(zip)
		altere[i] ^= 0x01
		ha := sha256.Sum256(altere)
		if Verifier(pubB64, ChargeScript("diagnostic", "1.0.0", ha[:]), sig) {
			t.Fatalf("archive altérée à l'octet %d acceptée", i)
		}
	}
	if Verifier(pubB64, ChargeScript("diagnostic", "1.0.1", h[:]), sig) {
		t.Error("autre version acceptée")
	}
	if Verifier(pubB64, ChargeScript("diagnostik", "1.0.0", h[:]), sig) {
		t.Error("autre slug accepté")
	}
	brute, _ := base64.StdEncoding.DecodeString(sig)
	for i := range brute {
		s := bytes.Clone(brute)
		s[i] ^= 0x80
		if Verifier(pubB64, ChargeScript("diagnostic", "1.0.0", h[:]), base64.StdEncoding.EncodeToString(s)) {
			t.Fatalf("signature altérée à l'octet %d acceptée", i)
		}
	}
	autre, _, _ := Generer()
	if Verifier(base64.StdEncoding.EncodeToString(autre), ChargeScript("diagnostic", "1.0.0", h[:]), sig) {
		t.Error("signature acceptée avec une autre clé")
	}
}

// TestChargeCroisee : une signature de script ne vaut ni pour un paquet
// de l'agent ni pour une rotation de clé, et réciproquement.
func TestChargeCroisee(t *testing.T) {
	pub, priv, _ := Generer()
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	h := sha256.Sum256([]byte("x"))
	script := ChargeScript("0.5.1", "arm64", h[:])
	agent := ChargeAgent("0.5.1", "arm64", h[:])
	cle := ChargeCle("0.5.1", "arm64")
	charges := [][]byte{script, agent, cle}
	for i, ci := range charges {
		sig := Signer(priv, ci)
		for j, cj := range charges {
			if i != j && Verifier(pubB64, cj, sig) {
				t.Errorf("signature de %q acceptée pour %q", ci, cj)
			}
		}
	}
}

func TestVerifierEntreesInvalides(t *testing.T) {
	pub, priv, _ := Generer()
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	c := []byte("charge")
	sig := Signer(priv, c)
	for _, e := range []struct{ pub, sig string }{
		{"", sig},
		{pubB64, ""},
		{"pas du base64 !", sig},
		{pubB64, "pas du base64 !"},
		{base64.StdEncoding.EncodeToString(pub[:31]), sig},
		{pubB64, sig[:len(sig)-4]},
		{base64.RawURLEncoding.EncodeToString(pub), sig},
	} {
		if Verifier(e.pub, c, e.sig) {
			t.Errorf("acceptée : pub %q sig %q", e.pub, e.sig)
		}
	}
	if Signer(priv[:10], c) != "" {
		t.Error("clé privée tronquée : signature rendue")
	}
}

// TestPaquetPur : le paquet n'importe que la bibliothèque standard et
// x/crypto, jamais le hub ni l'agent (relais-sign reste autonome).
func TestPaquetPur(t *testing.T) {
	fichiers, _ := filepath.Glob("*.go")
	for _, f := range fichiers {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && !strings.HasPrefix(p, "golang.org/x/crypto/") {
				t.Errorf("%s importe %s", f, p)
			}
		}
	}
}
