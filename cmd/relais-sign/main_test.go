package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/signature"
)

const phraseTest = "correct cheval pile agrafe"

// faux rend un terminal de test : entree sur l'entrée standard, phrases
// rendues dans l'ordre aux invites successives.
func faux(entree string, phrases ...string) (terminal, *bytes.Buffer) {
	var sortie bytes.Buffer
	return terminal{
		entree:   strings.NewReader(entree),
		sortie:   &sortie,
		messages: &bytes.Buffer{},
		phrase: func(string) ([]byte, error) {
			if len(phrases) == 0 {
				return nil, os.ErrClosed
			}
			p := phrases[0]
			phrases = phrases[1:]
			return []byte(p), nil
		},
	}, &sortie
}

func creerCle(t *testing.T, dossier string) (chemin, pub string) {
	t.Helper()
	chemin = filepath.Join(dossier, "key.relais")
	term, sortie := faux("", phraseTest, phraseTest)
	if err := lancer([]string{"keygen", "--out", chemin}, term); err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(sortie.String(), "\n") {
		if v, ok := strings.CutPrefix(l, "publique : "); ok {
			pub = v
		}
	}
	if pub == "" {
		t.Fatalf("clé publique absente de %q", sortie)
	}
	return chemin, pub
}

// TestRelaisSignAllerRetour : keygen, charge d'une archive, signature,
// vérification par relais-sign et par le paquet signature (le boîtier).
func TestRelaisSignAllerRetour(t *testing.T) {
	d := t.TempDir()
	cle, pub := creerCle(t, d)

	zip := filepath.Join(d, "diagnostic.zip")
	os.WriteFile(zip, []byte("PK\x03\x04 archive"), 0o600)
	term, sortie := faux("")
	if err := lancer([]string{"charge", "script", zip, "diagnostic", "1.2.0"}, term); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("PK\x03\x04 archive"))
	charge := signature.ChargeScript("diagnostic", "1.2.0", h[:])
	if sortie.String() != string(charge) {
		t.Fatalf("charge %q, %q attendue", sortie, charge)
	}
	fichierCharge := filepath.Join(d, "charge.txt")
	os.WriteFile(fichierCharge, charge, 0o600)

	term, sortie = faux("", phraseTest)
	if err := lancer([]string{"sign", "--key", cle, "--charge", fichierCharge}, term); err != nil {
		t.Fatal(err)
	}
	sig := strings.TrimSpace(sortie.String())
	if !signature.Verifier(pub, charge, sig) {
		t.Fatalf("signature %q refusée par le paquet signature", sig)
	}

	// Charge collée sur l'entrée standard (« - »), même signature.
	term, sortie = faux(string(charge), phraseTest)
	if err := lancer([]string{"sign", "--key", cle, "--charge", "-"}, term); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(sortie.String()) != sig {
		t.Errorf("signature par l'entrée standard %q, %q attendue", sortie, sig)
	}

	for _, args := range [][]string{
		{"verify", "--pub", pub, "--charge", fichierCharge, "--sig", sig},
		{"verify", "--key", cle, "--charge", fichierCharge, "--sig", sig},
	} {
		term, _ = faux("")
		if err := lancer(args, term); err != nil {
			t.Errorf("%v : %v", args, err)
		}
	}
	altere := filepath.Join(d, "altere.txt")
	os.WriteFile(altere, signature.ChargeScript("diagnostic", "1.2.1", h[:]), 0o600)
	term, _ = faux("")
	if err := lancer([]string{"verify", "--pub", pub, "--charge", altere, "--sig", sig}, term); err == nil {
		t.Error("charge altérée acceptée")
	}
}

func TestChargeAgent(t *testing.T) {
	d := t.TempDir()
	deb := filepath.Join(d, "relais-agent_0.5.1_arm64.deb")
	os.WriteFile(deb, []byte("!<arch>"), 0o600)
	term, sortie := faux("")
	if err := lancer([]string{"charge", "agent", deb, "0.5.1", "arm64"}, term); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("!<arch>"))
	if sortie.String() != string(signature.ChargeAgent("0.5.1", "arm64", h[:])) {
		t.Errorf("charge %q", sortie)
	}
	term, _ = faux("")
	if err := lancer([]string{"charge", "script", deb, "a\nb", "1"}, term); err == nil {
		t.Error("slug sur deux lignes accepté")
	}
}

// TestFichierCleSansClair : le fichier de clé (0600) ne contient pas la
// clé privée ; keygen n'écrase jamais un fichier existant.
func TestFichierCleSansClair(t *testing.T) {
	d := t.TempDir()
	cle, _ := creerCle(t, d)
	contenu, err := os.ReadFile(cle)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(cle); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	f, err := lireFichierCle(cle)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := signature.Dechiffrer(f.Privee, f.Kdf, phraseTest)
	if err != nil {
		t.Fatal(err)
	}
	for _, forme := range []string{
		string(priv.Seed()), hex.EncodeToString(priv.Seed()),
		base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(priv),
	} {
		if bytes.Contains(contenu, []byte(forme)) {
			t.Fatal("clé privée en clair dans le fichier")
		}
	}
	if bytes.Contains(contenu, []byte(phraseTest)) {
		t.Error("phrase de passe dans le fichier")
	}

	term, _ := faux("", phraseTest, phraseTest)
	if err := lancer([]string{"keygen", "--out", cle}, term); err == nil {
		t.Error("fichier de clé écrasé")
	}
	if apres, _ := os.ReadFile(cle); !bytes.Equal(apres, contenu) {
		t.Error("fichier de clé modifié")
	}
}

func TestKeygenPhrases(t *testing.T) {
	d := t.TempDir()
	for nom, phrases := range map[string][]string{
		"différentes": {phraseTest, phraseTest + "!"},
		"courte":      {"trop courte", "trop courte"},
	} {
		chemin := filepath.Join(d, nom)
		term, _ := faux("", phrases...)
		if err := lancer([]string{"keygen", "--out", chemin}, term); err == nil {
			t.Errorf("%s : clé créée", nom)
		}
		if _, err := os.Stat(chemin); err == nil {
			t.Errorf("%s : fichier écrit", nom)
		}
	}
}

func TestSignPhraseFausse(t *testing.T) {
	d := t.TempDir()
	cle, _ := creerCle(t, d)
	charge := string(signature.ChargeCle("0123456789abcdef", "cHVi"))
	term, sortie := faux(charge, "mauvaise phrase de passe")
	if err := lancer([]string{"sign", "--key", cle, "--charge", "-"}, term); err == nil {
		t.Error("signature avec une phrase fausse")
	}
	if sortie.Len() != 0 {
		t.Errorf("sortie %q", sortie)
	}
}

// TestSignChargeInconnue : relais-sign ne signe que des charges du
// contrat ; une charge collée depuis Windows (CRLF, sans fin de ligne)
// est ramenée à sa forme canonique.
func TestSignChargeInconnue(t *testing.T) {
	d := t.TempDir()
	cle, pub := creerCle(t, d)
	h := sha256.Sum256([]byte("x"))
	for _, c := range []string{
		"n'importe quoi",
		"relais-script-v1\ndiagnostic\n1.0.0\n",
		"relais-script-v1\ndiagnostic\n1.0.0\n" + hex.EncodeToString(h[:]) + "\nen trop\n",
		"relais-script-v2\ndiagnostic\n1.0.0\n" + hex.EncodeToString(h[:]) + "\n",
		"relais-script-v1\ndiagnostic\n1.0.0\nzz\n",
	} {
		term, sortie := faux(c, phraseTest)
		if err := lancer([]string{"sign", "--key", cle, "--charge", "-"}, term); err == nil || sortie.Len() != 0 {
			t.Errorf("%q signée", c)
		}
	}
	canon := signature.ChargeScript("diagnostic", "1.0.0", h[:])
	colle := strings.ReplaceAll(strings.TrimSuffix(string(canon), "\n"), "\n", "\r\n")
	term, sortie := faux(colle, phraseTest)
	if err := lancer([]string{"sign", "--key", cle, "--charge", "-"}, term); err != nil {
		t.Fatal(err)
	}
	if !signature.Verifier(pub, canon, strings.TrimSpace(sortie.String())) {
		t.Error("charge collée : signature hors de la forme canonique")
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"inconnue"}, {"sign"}, {"verify", "--pub", "x"}, {"charge", "script"}} {
		term, _ := faux("")
		if err := lancer(args, term); err == nil {
			t.Errorf("%v accepté", args)
		}
	}
	term, sortie := faux("")
	if err := lancer([]string{"version"}, term); err != nil || !strings.HasPrefix(sortie.String(), "relais-sign ") {
		t.Errorf("version : %q, %v", sortie, err)
	}
}

// TestUsageRenvoieAUnePageVivante : la page citée par l'usage existe et
// n'est pas un simple renvoi.
func TestUsageRenvoieAUnePageVivante(t *testing.T) {
	m := regexp.MustCompile(`voir (docs/\S+\.md)`).FindStringSubmatch(errUsage.Error())
	if m == nil {
		t.Fatalf("usage sans page : %q", errUsage)
	}
	b, err := os.ReadFile("../../" + m[1])
	if err != nil || bytes.Contains(b, []byte("déménagé")) {
		t.Errorf("%s : page absente ou renvoi (%v)", m[1], err)
	}
}

func TestLireLigne(t *testing.T) {
	r := strings.NewReader("phrase longue\r\nreste")
	p, err := lireLigne(r)
	if err != nil || string(p) != "phrase longue" {
		t.Errorf("%q, %v", p, err)
	}
	if r.Len() != len("reste") {
		t.Error("lu au-delà de la ligne")
	}
	if p, err := lireLigne(strings.NewReader(strings.Repeat("x", 1000))); err != nil || len(p) != 1000 {
		t.Errorf("%d, %v", len(p), err)
	}
	if _, err := lireLigne(strings.NewReader("")); err == nil {
		t.Error("ligne vide acceptée")
	}
}
