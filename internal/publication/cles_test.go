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

// TestClePriveeJamaisEnClair : la clé créée sur le hub, sans phrase,
// n'est en base que scellée par la clé maîtresse ; ni la page, ni les
// journaux ne portent la graine.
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

// TestCreationSansPhrase : la page sans clé propose la création d'un
// bouton, sans aucune phrase à saisir.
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

// TestCreationExigeElevation : sans élévation, aucune clé.
func TestCreationExigeElevation(t *testing.T) {
	b := nouveauBanc(t)
	w := envoyerSansElevation(b, "/settings/signing/create", url.Values{})
	if w.Code != http.StatusForbidden || b.compter(`SELECT COUNT(*) FROM cles_publication`) != 0 {
		t.Errorf("sans élévation : code %d", w.Code)
	}
}

// TestRemplacementSansRotation : une clé active ne se remplace pas par
// une création ou une déclaration ; seule la rotation signée passe.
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

// TestRotation : la nouvelle clé n'est active que signée par l'ancienne ;
// une clé du hub signe elle-même, sans phrase, la nouvelle clé du hub ou
// hors ligne ; une signature collée est vérifiée. Le boîtier reçoit la
// nouvelle clé avec sa signature de rotation.
func TestRotation(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	ancienne := b.creerCleHub()

	// Nouvelle clé du hub, signée par le hub avec l'ancienne.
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

	// Rotation vers une clé hors ligne : une signature collée d'une autre
	// charge est refusée ; sans signature, le hub signe avec sa clé.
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

// TestRotationHorsLigne : une clé hors ligne ne signe la suivante que
// par une signature collée de la charge affichée.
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

// TestRotationClePhrase : une clé chiffrée par phrase (avant la clé
// maîtresse) signe encore la suivante, par sa phrase ; une phrase fausse
// ne change rien. La nouvelle clé est scellée par la clé maîtresse.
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

// TestSigningRedirige : l'ancienne page des clés mène à Sources et
// signature ; un refus s'y affiche aussi.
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
