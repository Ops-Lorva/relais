package connexions

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// cleDeTest returns a fresh host key in authorized_keys format, without a
// line ending.
func cleDeTest(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(p)))
}

// TestAdresseDeclaree: only a declared, non-removed SSH address of a
// non-revoked box is returned, with its port and its displayed name.
func TestAdresseDeclaree(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	a, err := AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == 0 || a.Adresse.String() != "192.0.2.10" || a.Port != 22 || a.Nom != "sw-acces-01" || a.CleHote != "" || a.CleVue != "" {
		t.Fatalf("%+v", a)
	}
	for boitier, v := range map[int64]string{1: "ssh:192.0.2.20", 2: "ssh:192.0.2.10", 3: "ssh:192.0.2.10"} {
		if _, err := AdresseDeclaree(ctx, b.d, boitier, v); !errors.Is(err, ErrInconnue) {
			t.Errorf("%d %s : %v", boitier, v, err)
		}
	}
	for _, v := range []string{"telnet:192.0.2.11", "console:console1", "ssh:sw-acces-01", "ssh:192.0.2.010", ""} {
		if _, err := AdresseDeclaree(ctx, b.d, 1, v); !errors.Is(err, ErrInconnue) {
			t.Errorf("%q : %v", v, err)
		}
	}
	b.d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 1`)
	if _, err := AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10"); !errors.Is(err, ErrInconnue) {
		t.Errorf("boîtier révoqué : %v", err)
	}
}

// TestCleHoteRetenue: the first key presented is retained; a second one
// never replaces the first (two concurrent first connections); the
// different seen key is recorded without replacing anything.
func TestCleHoteRetenue(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	a, _ := AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	k1, k2 := cleDeTest(t), cleDeTest(t)
	if r, err := RetenirCleHote(ctx, b.d, a.ID, k1); err != nil || r != k1 {
		t.Fatalf("première : %q %v", r, err)
	}
	if r, err := RetenirCleHote(ctx, b.d, a.ID, k2); err != nil || r != k1 {
		t.Fatalf("seconde : %q %v", r, err)
	}
	if err := NoterCleVue(ctx, b.d, a.ID, k2); err != nil {
		t.Fatal(err)
	}
	a, _ = AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	if a.CleHote != k1 || a.CleVue != k2 {
		t.Fatalf("%+v", a)
	}
	if s := b.texte(`SELECT cle_hote_vue_le > 0 FROM connexions_declarees WHERE id = ?`, a.ID); s != "1" {
		t.Fatalf("date de la clé vue : %s", s)
	}
	if !strings.HasPrefix(Empreinte(k1), "SHA256:") || Empreinte(k1) == Empreinte(k2) || Empreinte("pas une clé") != "" {
		t.Fatal("empreintes")
	}
}

// TestAccepterCleHote: only an elevated admin accepts the seen key, the
// one whose fingerprint they read; it is logged with both fingerprints.
func TestAccepterCleHote(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	a, _ := AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	k1, k2, k3 := cleDeTest(t), cleDeTest(t), cleDeTest(t)
	RetenirCleHote(ctx, b.d, a.ID, k1)
	chemin := "/devices/1/connections/ssh:192.0.2.10/hostkey"
	form := url.Values{"empreinte": {Empreinte(k2)}, "retour": {"terminal"}}
	if err := AccepterCleHote(ctx, b.d, bruno, 1, "ssh:192.0.2.10", Empreinte(k2)); !errors.Is(err, ErrInconnue) {
		t.Fatalf("sans clé vue : %v", err)
	}
	NoterCleVue(ctx, b.d, a.ID, k2)
	if err := AccepterCleHote(ctx, b.d, lea, 1, "ssh:192.0.2.10", Empreinte(k2)); !errors.Is(err, ErrInterdit) {
		t.Fatalf("technicienne : %v", err)
	}
	if err := AccepterCleHote(ctx, b.d, marc, 1, "ssh:192.0.2.10", Empreinte(k2)); !errors.Is(err, ErrInconnue) {
		t.Fatalf("autre site : %v", err)
	}
	if w := b.poster(bruno.ID, false, chemin, form); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if w := b.poster(lea.ID, true, chemin, form); w.Code != http.StatusForbidden {
		t.Fatalf("technicienne élevée : %d", w.Code)
	}
	// The key has changed again since it was displayed: the fingerprint read
	// is no longer valid.
	if w := b.poster(bruno.ID, true, chemin, url.Values{"empreinte": {Empreinte(k3)}}); w.Code != http.StatusConflict {
		t.Fatalf("autre empreinte : %d", w.Code)
	}
	a, _ = AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	if a.CleHote != k1 || a.CleVue != k2 {
		t.Fatalf("changée par un refus : %+v", a)
	}
	w := b.poster(bruno.ID, true, chemin, form)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1/terminal?c=ssh%3A192.0.2.10" {
		t.Fatalf("admin élevé : %d %q", w.Code, w.Header().Get("Location"))
	}
	a, _ = AdresseDeclaree(ctx, b.d, 1, "ssh:192.0.2.10")
	if a.CleHote != k2 || a.CleVue != "" {
		t.Fatalf("après acceptation : %+v", a)
	}
	if s := b.texte(`SELECT acteur || '|' || boitier_id || '|' || detail FROM journal WHERE action = 'connexions.audit.host_key_accepted'`); s != "Bruno|1|ssh:192.0.2.10 "+Empreinte(k1)+" → "+Empreinte(k2) {
		t.Fatalf("journal : %q", s)
	}
}
