package publication

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"html"
	"log"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestClePriveeJamaisEnClair: the key created on the hub, without a
// passphrase, is only in the database sealed by the master key; neither
// the page nor the logs carry the seed.
func TestClePriveeJamaisEnClair(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(nil) })
	b := nouveauBanc(t)
	c := b.creerCleHub()
	if c.HorsLigne || c.Phrase || c.ID == "" {
		t.Fatalf("clé : %+v", c)
	}
	var blob []byte
	b.d.DB.QueryRow(`SELECT privee FROM cles_publication WHERE id = ?`, c.ID).Scan(&blob)
	priv := b.privee(c.ID)
	if bytes.Contains(blob, priv.Seed()) {
		t.Error("graine en clair dans la base")
	}
	if signature.ID(priv.Public().(ed25519.PublicKey)) != c.ID {
		t.Error("id sans rapport avec la clé")
	}
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/sources", nil).Body.String())
	secret := base64.StdEncoding.EncodeToString(priv.Seed())
	if strings.Contains(page, secret) || strings.Contains(logs.String(), secret) || b.compter(`SELECT COUNT(*) FROM journal WHERE detail LIKE ?`, "%"+secret+"%") > 0 {
		t.Error("graine affichée ou journalisée")
	}
	if !strings.Contains(page, c.ID) || !strings.Contains(page, c.Empreinte()) {
		t.Errorf("page sans id ni empreinte :\n%s", page)
	}
	if strings.Contains(page, `type="password"`) {
		t.Error("phrase de passe demandée pour une clé du hub")
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_created' AND detail = ?`, c.ID) != 1 {
		t.Error("création non journalisée")
	}
}

// TestCreationSansPhrase: the page without a key offers creation with a
// button, without any passphrase to enter.
func TestCreationSansPhrase(t *testing.T) {
	b := nouveauBanc(t)
	page := b.envoyer(admin, "GET", "/settings/sources", nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `action="/settings/signing/create"`) {
		t.Fatalf("page (%d) sans création :\n%s", page.Code, page.Body)
	}
	if strings.Contains(page.Body.String(), `type="password"`) {
		t.Error("phrase de passe demandée à la création")
	}
}

// TestCreationExigeElevation: without elevation, no key.
func TestCreationExigeElevation(t *testing.T) {
	b := nouveauBanc(t)
	w := envoyerSansElevation(b, "/settings/signing/create", url.Values{})
	if w.Code != http.StatusForbidden || b.compter(`SELECT COUNT(*) FROM cles_publication`) != 0 {
		t.Errorf("sans élévation : code %d", w.Code)
	}
}

// TestRemplacementSansRotation: an active key is not replaced by a
// creation or a declaration; only the signed rotation goes through.
func TestRemplacementSansRotation(t *testing.T) {
	b := nouveauBanc(t)
	c := b.creerCleHub()
	_, pub, _ := cleHorsLigne(t)
	if w := b.envoyer(admin, "POST", "/settings/signing/create", url.Values{}); w.Code != http.StatusConflict {
		t.Errorf("création par-dessus : code %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {pub}}); w.Code != http.StatusConflict {
		t.Errorf("déclaration par-dessus : code %d", w.Code)
	}
	if a, _ := CleActive(context.Background(), b.d); a.ID != c.ID {
		t.Errorf("clé active %s, attendu %s", a.ID, c.ID)
	}
}

// TestRotation: the new key is only active signed by the old one; a hub
// key itself signs, without a passphrase, the new hub or offline key; a
// pasted signature is verified. The box receives the new key with its
// rotation signature.
func TestRotation(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	ancienne := b.creerCleHub()

	// New hub key, signed by the hub with the old one.
	w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("rotation : code %d\n%s", w.Code, w.Body)
	}
	nouvelle, err := CleActive(ctx, b.d)
	if err != nil || nouvelle.ID == ancienne.ID || nouvelle.RotationPar != ancienne.ID || nouvelle.HorsLigne || nouvelle.Phrase {
		t.Fatalf("clé active %+v (%v)", nouvelle, err)
	}
	if !signature.Verifier(ancienne.Publique, signature.ChargeCle(nouvelle.ID, nouvelle.Publique), nouvelle.RotationSignature) {
		t.Error("signature de rotation fausse")
	}
	if b.compter(`SELECT COUNT(*) FROM cles_publication WHERE id = ? AND retiree_le IS NOT NULL`, ancienne.ID) != 1 {
		t.Error("ancienne clé non retirée")
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_rotated'`) != 1 {
		t.Error("rotation non journalisée")
	}

	// Rotation to an offline key: a pasted signature of another payload is
	// refused; without a signature, the hub signs with its key.
	id3, pub3, _ := cleHorsLigne(t)
	priv := b.privee(nouvelle.ID)
	faux := signature.Signer(priv, signature.ChargeCle(ancienne.ID, ancienne.Publique))
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub3}, "signature": {faux}}); w.Code != http.StatusBadRequest {
		t.Errorf("signature d'une autre charge : code %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub3}}); w.Code != http.StatusSeeOther {
		t.Fatalf("rotation hors ligne : code %d\n%s", w.Code, w.Body)
	}
	troisieme, _ := CleActive(ctx, b.d)
	if troisieme.ID != id3 || !troisieme.HorsLigne || troisieme.RotationPar != nouvelle.ID {
		t.Fatalf("clé active %+v", troisieme)
	}
	sig := troisieme.RotationSignature
	if !signature.Verifier(nouvelle.Publique, signature.ChargeCle(id3, pub3), sig) {
		t.Error("signature de rotation hors ligne fausse")
	}

	// A box that only knows the first key receives the chain, in order; a
	// fresh box, the only active key.
	b.d.DB.Exec(`UPDATE boitiers SET confiance = ? WHERE id = 4`, `{"cles":["`+ancienne.ID+`"],"refusee":""}`)
	b.agents.Connecter(4)
	b.agents.Connecter(5)
	var ids []string
	for _, m := range b.messages(4, agentproto.TClePublication) {
		var cp agentproto.ClePublication
		m.Lire(&cp)
		ids = append(ids, cp.ID)
		if cp.ID == id3 && (cp.SigneePar != nouvelle.ID || cp.SignatureRotation != sig) {
			t.Errorf("rotation transmise : %+v", cp)
		}
	}
	if strings.Join(ids, ",") != nouvelle.ID+","+id3 {
		t.Errorf("boîtier 4 : clés %v", ids)
	}
	ms := b.messages(5, agentproto.TClePublication)
	var cp agentproto.ClePublication
	if len(ms) != 1 || ms[0].Lire(&cp) != nil || cp.ID != id3 {
		t.Errorf("boîtier 5 : %d message(s), %+v", len(ms), cp)
	}
}

// TestRotationHorsLigne: an offline key only signs the next one through a
// pasted signature of the displayed payload.
func TestRotationHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	_, pub, priv := cleHorsLigne(t)
	if _, err := declarerCle(ctx, b.d, admin, pub); err != nil {
		t.Fatal(err)
	}
	id2, pub2, _ := cleHorsLigne(t)
	charge := string(signature.ChargeCle(id2, pub2))
	page := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub2}, "etape": {"charge"}}).Body.String()
	if !strings.Contains(page, "relais-cle-v1\n"+id2+"\n") {
		t.Errorf("charge de rotation non affichée :\n%s", page)
	}
	for _, f := range []url.Values{
		{"nouvelle": {"hors_ligne"}, "publique": {pub2}},
		{"nouvelle": {"hub"}},
	} {
		if w := b.envoyer(admin, "POST", "/settings/signing/rotate", f); w.Code != http.StatusBadRequest {
			t.Errorf("%v sans signature : code %d", f, w.Code)
		}
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub2},
		"signature": {signature.Signer(priv, []byte(charge))}}); w.Code != http.StatusSeeOther {
		t.Fatalf("rotation : code %d\n%s", w.Code, w.Body)
	}
	if c, _ := CleActive(ctx, b.d); c.ID != id2 {
		t.Errorf("clé active %+v", c)
	}
}

// TestRotationClePhrase: a passphrase-encrypted key (before the master
// key) still signs the next one, through its passphrase; a wrong
// passphrase changes nothing. The new key is sealed by the master key.
func TestRotationClePhrase(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	ancienne, _ := b.creerClePhrase()
	page := b.envoyer(admin, "GET", "/settings/sources", nil).Body.String()
	if !strings.Contains(page, `name="ancienne_phrase"`) {
		t.Errorf("phrase de la clé en service non demandée :\n%s", page)
	}
	w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"}, "ancienne_phrase": {"pas la bonne phrase"}})
	if w.Code != http.StatusForbidden {
		t.Errorf("phrase fausse : code %d", w.Code)
	}
	if a, _ := CleActive(ctx, b.d); a.ID != ancienne.ID || b.compter(`SELECT COUNT(*) FROM cles_publication`) != 1 {
		t.Fatal("rotation passée avec une phrase fausse")
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"}, "ancienne_phrase": {phraseEssai}}); w.Code != http.StatusSeeOther {
		t.Fatalf("rotation : code %d\n%s", w.Code, w.Body)
	}
	nouvelle, _ := CleActive(ctx, b.d)
	if nouvelle.RotationPar != ancienne.ID || nouvelle.Phrase || nouvelle.HorsLigne ||
		!signature.Verifier(ancienne.Publique, signature.ChargeCle(nouvelle.ID, nouvelle.Publique), nouvelle.RotationSignature) {
		t.Fatalf("clé active %+v", nouvelle)
	}
	b.privee(nouvelle.ID)
}

// TestDeclarationHorsLigne: the public key of a relais-sign is kept
// without a private part.
func TestDeclarationHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	id, pub, _ := cleHorsLigne(t)
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {"pas une clé"}}); w.Code != http.StatusBadRequest {
		t.Errorf("clé invalide : code %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {" " + pub + "\n"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("déclaration : code %d\n%s", w.Code, w.Body)
	}
	c, err := CleActive(context.Background(), b.d)
	if err != nil || c.ID != id || !c.HorsLigne || c.Publique != pub {
		t.Fatalf("%+v %v", c, err)
	}
	if b.compter(`SELECT COUNT(*) FROM cles_publication WHERE privee IS NULL`) != 1 {
		t.Error("partie privée gardée")
	}
}

// TestSansCle: no key, ErrPasDeCle.
func TestSansCle(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := CleActive(context.Background(), b.d); !errors.Is(err, ErrPasDeCle) {
		t.Errorf("err = %v", err)
	}
}

// TestSigningRedirige: the old keys page leads to Sources et signature; a
// refusal is displayed there too.
func TestSigningRedirige(t *testing.T) {
	b := nouveauBanc(t)
	w := b.envoyer(admin, "GET", "/settings/signing", nil)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings/sources" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	w = b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {"pas une clé"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "<h2>Signature") || !strings.Contains(w.Body.String(), `class="on" href="/settings/sources"`) {
		t.Errorf("refus : %d", w.Code)
	}
	b.creerCleHub()
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"}}); w.Header().Get("Location") != "/settings/sources" {
		t.Errorf("après rotation : %q", w.Header().Get("Location"))
	}
}

// TestReemballerClesMaitre: a change of master key reseals the hub's
// private keys under the new one; the key, its id and its signatures stay.
func TestReemballerClesMaitre(t *testing.T) {
	b := nouveauBanc(t)
	c := b.creerCleHub()
	avant := b.privee(c.ID)
	cle := make([]byte, chiffrement.TailleCle)
	cle[0] = 7
	nouveau, err := chiffrement.NouveauTrousseau(cle)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := b.d.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := ReemballerCles(ctx, tx, b.d.Cles, nouveau); err != nil || n != 1 {
		t.Fatalf("réemballées : %d, %v", n, err)
	}
	if n, err := VerifierCles(ctx, tx, nouveau); err != nil || n != 1 {
		t.Fatalf("vérifiées : %d, %v", n, err)
	}
	if _, err := VerifierCles(ctx, tx, b.d.Cles); err == nil {
		t.Fatal("ancienne clé maîtresse encore valable")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	b.d.Cles = nouveau
	if !bytes.Equal(b.privee(c.ID), avant) {
		t.Fatal("clé de publication changée")
	}
}
