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
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestClePriveeJamaisEnClair : la clé créée sur le hub n'est en base que
// chiffrée ; ni la page, ni les journaux ne portent la phrase.
func TestClePriveeJamaisEnClair(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(nil) })
	b := nouveauBanc(t)
	c := b.creerCleHub()
	if c.HorsLigne || c.ID == "" {
		t.Fatalf("clé : %+v", c)
	}
	var blob []byte
	var kdf string
	b.d.DB.QueryRow(`SELECT privee, kdf FROM cles_publication WHERE id = ?`, c.ID).Scan(&blob, &kdf)
	priv, err := signature.Dechiffrer(blob, kdf, phraseEssai)
	if err != nil {
		t.Fatalf("clé illisible avec la phrase : %v", err)
	}
	if bytes.Contains(blob, priv.Seed()) {
		t.Error("graine en clair dans la base")
	}
	if signature.ID(priv.Public().(ed25519.PublicKey)) != c.ID {
		t.Error("id sans rapport avec la clé")
	}
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/signing", nil).Body.String())
	for _, secret := range []string{phraseEssai, base64.StdEncoding.EncodeToString(priv.Seed())} {
		if strings.Contains(page, secret) || strings.Contains(logs.String(), secret) || b.compter(`SELECT COUNT(*) FROM journal WHERE detail LIKE ?`, "%"+secret+"%") > 0 {
			t.Errorf("secret %q affiché ou journalisé", secret)
		}
	}
	if !strings.Contains(page, c.ID) || !strings.Contains(page, c.Empreinte()) {
		t.Errorf("page sans id ni empreinte :\n%s", page)
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_created' AND detail = ?`, c.ID) != 1 {
		t.Error("création non journalisée")
	}
}

// TestCreationExigeElevation : sans élévation, aucune clé.
func TestCreationExigeElevation(t *testing.T) {
	b := nouveauBanc(t)
	r := url.Values{"phrase": {phraseEssai}, "phrase2": {phraseEssai}}
	req := b.envoyer(admin, "GET", "/settings/signing", nil)
	if req.Code != http.StatusOK {
		t.Fatalf("page : %d", req.Code)
	}
	w := envoyerSansElevation(b, "/settings/signing/create", r)
	if w.Code != http.StatusForbidden || b.compter(`SELECT COUNT(*) FROM cles_publication`) != 0 {
		t.Errorf("sans élévation : code %d", w.Code)
	}
}

// TestPhraseCourteOuDifferente : phrase de moins de 12 caractères, ou
// deux saisies différentes : refus.
func TestPhraseCourteOuDifferente(t *testing.T) {
	b := nouveauBanc(t)
	for _, f := range []url.Values{
		{"phrase": {"courte"}, "phrase2": {"courte"}},
		{"phrase": {phraseEssai}, "phrase2": {phraseEssai2}},
	} {
		if w := b.envoyer(admin, "POST", "/settings/signing/create", f); w.Code != http.StatusBadRequest {
			t.Errorf("%v : code %d", f, w.Code)
		}
	}
	if n := b.compter(`SELECT COUNT(*) FROM cles_publication`); n != 0 {
		t.Errorf("%d clé(s) créée(s)", n)
	}
}

// TestRemplacementSansRotation : une clé active ne se remplace pas par
// une création ou une déclaration ; seule la rotation signée passe.
func TestRemplacementSansRotation(t *testing.T) {
	b := nouveauBanc(t)
	c := b.creerCleHub()
	_, pub, _ := cleHorsLigne(t)
	if w := b.envoyer(admin, "POST", "/settings/signing/create", url.Values{"phrase": {phraseEssai2}, "phrase2": {phraseEssai2}}); w.Code != http.StatusConflict {
		t.Errorf("création par-dessus : code %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {pub}}); w.Code != http.StatusConflict {
		t.Errorf("déclaration par-dessus : code %d", w.Code)
	}
	if a, _ := CleActive(context.Background(), b.d); a.ID != c.ID {
		t.Errorf("clé active %s, attendu %s", a.ID, c.ID)
	}
}

// TestRotation : la nouvelle clé n'est active que signée par l'ancienne
// (phrase de l'ancienne, ou signature collée vérifiée) ; le boîtier
// reçoit la nouvelle clé avec sa signature de rotation.
func TestRotation(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	ancienne := b.creerCleHub()

	// Phrase de l'ancienne fausse : rien ne change.
	w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"},
		"phrase": {phraseEssai2}, "phrase2": {phraseEssai2}, "ancienne_phrase": {"pas la bonne phrase"}})
	if w.Code != http.StatusForbidden {
		t.Errorf("phrase de l'ancienne fausse : code %d", w.Code)
	}
	if a, _ := CleActive(ctx, b.d); a.ID != ancienne.ID || b.compter(`SELECT COUNT(*) FROM cles_publication`) != 1 {
		t.Fatal("rotation passée avec une phrase fausse")
	}

	// Phrase de l'ancienne juste : nouvelle clé du hub, signée.
	w = b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"},
		"phrase": {phraseEssai2}, "phrase2": {phraseEssai2}, "ancienne_phrase": {phraseEssai}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("rotation : code %d\n%s", w.Code, w.Body)
	}
	nouvelle, err := CleActive(ctx, b.d)
	if err != nil || nouvelle.ID == ancienne.ID || nouvelle.RotationPar != ancienne.ID {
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

	// Rotation vers une clé hors ligne, autorisée par une signature collée
	// de la clé du hub (calculée ici avec sa phrase).
	id3, pub3, _ := cleHorsLigne(t)
	charge := string(signature.ChargeCle(id3, pub3))
	page := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub3}, "etape": {"charge"}}).Body.String()
	if !strings.Contains(page, "relais-cle-v1\n"+id3+"\n") {
		t.Errorf("charge de rotation non affichée :\n%s", page)
	}
	var blob []byte
	var kdf string
	b.d.DB.QueryRow(`SELECT privee, kdf FROM cles_publication WHERE id = ?`, nouvelle.ID).Scan(&blob, &kdf)
	priv, _ := signature.Dechiffrer(blob, kdf, phraseEssai2)
	sig := signature.Signer(priv, []byte(charge))
	// Une signature d'une autre charge est refusée.
	faux := signature.Signer(priv, signature.ChargeCle(ancienne.ID, ancienne.Publique))
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub3}, "signature": {faux}}); w.Code != http.StatusBadRequest {
		t.Errorf("signature d'une autre charge : code %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hors_ligne"}, "publique": {pub3}, "signature": {sig}}); w.Code != http.StatusSeeOther {
		t.Fatalf("rotation hors ligne : code %d\n%s", w.Code, w.Body)
	}
	troisieme, _ := CleActive(ctx, b.d)
	if troisieme.ID != id3 || !troisieme.HorsLigne || troisieme.RotationPar != nouvelle.ID {
		t.Fatalf("clé active %+v", troisieme)
	}

	// Un boîtier qui ne connaît que la première clé reçoit la chaîne, dans
	// l'ordre ; un boîtier neuf, la seule clé active.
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

// TestDeclarationHorsLigne : la clé publique d'un relais-sign est gardée
// sans partie privée.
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

// TestSansCle : pas de clé, ErrPasDeCle.
func TestSansCle(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := CleActive(context.Background(), b.d); !errors.Is(err, ErrPasDeCle) {
		t.Errorf("err = %v", err)
	}
}
