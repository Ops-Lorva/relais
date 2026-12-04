package scripts

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// cleTest est une clé de publication de test.
type cleTest struct {
	id, publique string
	priv         ed25519.PrivateKey
}

func nouvelleCle(t *testing.T) cleTest {
	t.Helper()
	pub, priv, err := signature.Generer()
	if err != nil {
		t.Fatal(err)
	}
	return cleTest{signature.ID(pub), base64.StdEncoding.EncodeToString(pub), priv}
}

// annonce rend le message cle_publication de k, signé par par (rotation)
// si par n'est pas nil.
func (k cleTest) annonce(par *cleTest) agentproto.ClePublication {
	c := agentproto.ClePublication{ID: k.id, Publique: k.publique}
	if par != nil {
		c.SignatureRotation = signature.Signer(par.priv, signature.ChargeCle(k.id, k.publique))
		c.SigneePar = par.id
	}
	return c
}

func chargerTest(t *testing.T, dossier string) *confiance {
	t.Helper()
	c, err := chargerConfiance(dossier)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestCleNonConfiance : la première clé reçue est gardée ; une autre,
// sans rotation signée, est refusée et mise en attente ; une charge signée
// par une clé hors de confiance.json est refusée.
func TestCleNonConfiance(t *testing.T) {
	dossier := t.TempDir()
	a, b := nouvelleCle(t), nouvelleCle(t)
	c := chargerTest(t, dossier)
	if e := c.recevoir(a.annonce(nil), time.Unix(100, 0)); len(e.Cles) != 1 || e.Cles[0] != a.id || e.Refusee != "" {
		t.Fatalf("première clé : %+v", e)
	}
	if e := c.recevoir(b.annonce(nil), time.Unix(200, 0)); len(e.Cles) != 1 || e.Refusee != b.id {
		t.Fatalf("seconde clé non signée : %+v", e)
	}
	// Une clé dont l'id ne correspond pas à la clé publique est ignorée.
	faux := b.annonce(&a)
	faux.ID = "0000000000000000"
	if e := c.recevoir(faux, time.Unix(300, 0)); e.Refusee != "0000000000000000" || len(c.attente()) != 1 {
		t.Fatalf("id faux : %+v %+v", e, c.attente())
	}

	charge := []byte("relais-script-v1\nx\n1\nab\n")
	if !c.verifier(a.id, charge, signature.Signer(a.priv, charge)) {
		t.Fatal("signature de la clé de confiance refusée")
	}
	if c.verifier(b.id, charge, signature.Signer(b.priv, charge)) {
		t.Fatal("signature d'une clé hors confiance acceptée")
	}
	if c.verifier(a.id, charge, signature.Signer(b.priv, charge)) {
		t.Fatal("signature d'une autre clé acceptée sous l'id de confiance")
	}

	// Relu depuis le disque, par l'aide root (T11) aussi.
	c2 := chargerTest(t, dossier)
	if l := c2.cles(); len(l) != 1 || l[0] != a.id {
		t.Fatalf("relu : %v", l)
	}
	if l := c2.attente(); len(l) != 1 || l[0].ID != b.id || !strings.HasPrefix(l[0].Empreinte, "SHA256:") || l[0].Recue != 200 {
		t.Fatalf("attente relue : %+v", l)
	}
	if err := VerifierSignature(dossier, a.id, charge, signature.Signer(a.priv, charge)); err != nil {
		t.Fatal(err)
	}
	if err := VerifierSignature(dossier, b.id, charge, signature.Signer(b.priv, charge)); !errors.Is(err, ErrSignature) {
		t.Fatalf("VerifierSignature hors confiance : %v", err)
	}
	if st, err := os.Stat(filepath.Join(dossier, fichierConfiance)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("confiance.json : %v %v", st, err)
	}
}

// TestRotationSignee : une clé signée par une clé de confiance est
// acceptée ; signée par une clé hors confiance, ou mal signée, refusée.
func TestRotationSignee(t *testing.T) {
	a, b, x := nouvelleCle(t), nouvelleCle(t), nouvelleCle(t)
	c := chargerTest(t, t.TempDir())
	c.recevoir(a.annonce(nil), time.Unix(1, 0))
	if e := c.recevoir(b.annonce(&x), time.Unix(2, 0)); e.Refusee != b.id {
		t.Fatalf("rotation signée par une clé inconnue : %+v", e)
	}
	mauvaise := b.annonce(&a)
	mauvaise.SignatureRotation = signature.Signer(a.priv, signature.ChargeCle(b.id, x.publique))
	if e := c.recevoir(mauvaise, time.Unix(3, 0)); e.Refusee != b.id {
		t.Fatalf("rotation mal signée : %+v", e)
	}
	e := c.recevoir(b.annonce(&a), time.Unix(4, 0))
	if e.Refusee != "" || len(e.Cles) != 2 || len(c.attente()) != 0 {
		t.Fatalf("rotation signée : %+v, attente %+v", e, c.attente())
	}
	// Déjà de confiance : rien ne change.
	if e := c.recevoir(b.annonce(nil), time.Unix(5, 0)); e.Refusee != "" || len(e.Cles) != 2 {
		t.Fatalf("clé connue : %+v", e)
	}
}

// TestCleAccepteeLocalement : un technicien accepte sur le boîtier la clé
// en attente dont l'empreinte (ou l'id) lui est montrée ; une autre
// empreinte ne change rien.
func TestCleAccepteeLocalement(t *testing.T) {
	dossier := t.TempDir()
	a, b := nouvelleCle(t), nouvelleCle(t)
	c := chargerTest(t, dossier)
	c.recevoir(a.annonce(nil), time.Unix(1, 0))
	c.recevoir(b.annonce(nil), time.Unix(2, 0))
	if err := c.accepter("lea", "SHA256:inconnue"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("empreinte inconnue : %v", err)
	}
	attente := c.attente()
	if len(attente) != 1 {
		t.Fatalf("attente %+v", attente)
	}
	if err := c.accepter("lea", " "+attente[0].Empreinte+" "); err != nil {
		t.Fatal(err)
	}
	if l := chargerTest(t, dossier).cles(); len(l) != 2 || l[1] != b.id {
		t.Fatalf("clés après acceptation : %v", l)
	}
	if len(c.attente()) != 0 {
		t.Fatalf("attente après acceptation : %+v", c.attente())
	}
	charge := []byte("relais-agent-v1\n0.5.1\narm64\nab\n")
	if !c.verifier(b.id, charge, signature.Signer(b.priv, charge)) {
		t.Fatal("clé acceptée localement non utilisée")
	}
}
