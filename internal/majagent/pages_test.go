package majagent

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestPageAgentAdminSeul : la page est à l'admin ; elle montre les
// versions disponibles, les paquets du hub et la version de chaque boîtier.
func TestPageAgentAdminSeul(t *testing.T) {
	nouveauGitHub(t)
	b := pret(t)
	if w := b.envoyer(lea, "GET", "/settings/agent", nil, false); w.Code != http.StatusForbidden {
		t.Fatalf("technicienne : %d", w.Code)
	}
	w := b.envoyer(admin, "GET", "/settings/agent", nil, false)
	page := html.UnescapeString(w.Body.String())
	if w.Code != http.StatusOK {
		t.Fatalf("admin : %d\n%s", w.Code, page)
	}
	for _, attendu := range []string{"0.6.0-rc.1", "0.5.1", "armhf", "arm64", "Relais-13", "Relais-14", `href="/settings/agent"`} {
		if !strings.Contains(page, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(page, "Relais-15") {
		t.Error("boîtier révoqué affiché")
	}
	if strings.Contains(page, "hub-0.5.1") {
		t.Error("Release du hub proposée")
	}
}

// TestPageGitHubInjoignable : sans GitHub, la page s'affiche quand même.
func TestPageGitHubInjoignable(t *testing.T) {
	b := pret(t)
	ancienne := apiGitHub
	apiGitHub = "https://127.0.0.1:1"
	t.Cleanup(func() { apiGitHub = ancienne })
	w := b.envoyer(admin, "GET", "/settings/agent", nil, false)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "0.5.1") {
		t.Fatalf("page : %d", w.Code)
	}
}

// TestSignerVersion : la signature d'une version demande l'élévation,
// sans phrase : le hub signe avec sa clé.
func TestSignerVersion(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCle()
	arm := b.paquet("0.5.2", "arm64")
	page := b.envoyer(admin, "GET", "/settings/agent", nil, false).Body.String()
	if !strings.Contains(page, `action="/settings/agent/sign"`) || strings.Contains(page, `type="password"`) {
		t.Errorf("formulaire de signature :\n%s", page)
	}
	f := url.Values{"version": {"0.5.2"}}
	if w := b.envoyer(admin, "POST", "/settings/agent/sign", f, false); w.Code == http.StatusSeeOther {
		t.Fatal("signature sans élévation")
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures WHERE type = 'agent'`); n != 0 {
		t.Fatalf("%d signatures après refus", n)
	}
	if w := b.envoyer(admin, "POST", "/settings/agent/sign", f, true); w.Code != http.StatusSeeOther {
		t.Fatalf("signature : %d\n%s", w.Code, w.Body)
	}
	var sig, sha string
	var taille int64
	if err := b.d.DB.QueryRow(`SELECT signature, sha256, taille FROM signatures WHERE type = 'agent' AND objet_id = ? AND hors_ligne = 0`, arm.ID).Scan(&sig, &sha, &taille); err != nil {
		t.Fatal(err)
	}
	brut, _ := hex.DecodeString(arm.SHA256)
	if sha != arm.SHA256 || taille != arm.Taille || !signature.Verifier(b.cle, signature.ChargeAgent("0.5.2", "arm64", brut), sig) {
		t.Errorf("signature : %s %s %d", sig, sha, taille)
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'majagent.audit.signed' AND detail LIKE '0.5.2%'`) != 1 {
		t.Error("signature non journalisée")
	}
}

// TestSignerVersionClePhrase : une clé chiffrée par phrase (avant la clé
// maîtresse) signe par sa phrase ; une phrase fausse ne signe rien.
func TestSignerVersionClePhrase(t *testing.T) {
	b := nouveauBanc(t)
	b.creerClePhrase()
	arm := b.paquet("0.5.2", "arm64")
	if page := b.envoyer(admin, "GET", "/settings/agent", nil, false).Body.String(); !strings.Contains(page, `name="phrase"`) {
		t.Errorf("phrase non demandée :\n%s", page)
	}
	if w := b.envoyer(admin, "POST", "/settings/agent/sign", url.Values{"version": {"0.5.2"}, "phrase": {"phrase de passe fausse"}}, true); w.Code != http.StatusForbidden {
		t.Errorf("phrase fausse : %d", w.Code)
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures WHERE type = 'agent'`); n != 0 {
		t.Fatalf("%d signatures après refus", n)
	}
	if w := b.envoyer(admin, "POST", "/settings/agent/sign", url.Values{"version": {"0.5.2"}, "phrase": {phraseEssai}}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("signature : %d\n%s", w.Code, w.Body)
	}
	if b.compter(`SELECT COUNT(*) FROM signatures WHERE type = 'agent' AND objet_id = ?`, arm.ID) != 1 {
		t.Error("signature non gardée")
	}
}

func TestSignerVersionHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	pub, priv, _ := signature.Generer()
	b.cle = base64.StdEncoding.EncodeToString(pub)
	b.d.DB.Exec(`INSERT INTO cles_publication (id, publique, cree_par, cree_le) VALUES (?, ?, 1, 0)`, signature.ID(pub), b.cle)
	p := b.paquet("0.5.2", "armhf")
	h := sha256.Sum256(fauxDeb("0.5.2", "armhf"))
	charge := signature.ChargeAgent("0.5.2", "armhf", h[:])
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/agent", nil, false).Body.String())
	if !strings.Contains(page, string(charge)) {
		t.Errorf("charge à signer absente :\n%s", page)
	}
	f := url.Values{"version": {"0.5.2"}, "signature_armhf": {signature.Signer(priv, charge)}}
	if w := b.envoyer(admin, "POST", "/settings/agent/sign", f, true); w.Code != http.StatusSeeOther {
		t.Fatalf("signature collée : %d\n%s", w.Code, w.Body)
	}
	if b.compter(`SELECT COUNT(*) FROM signatures WHERE type = 'agent' AND objet_id = ? AND hors_ligne = 1`, p.ID) != 1 {
		t.Error("signature hors ligne non gardée")
	}
}

// TestTeleversement : un .deb nommé comme ceux de la Release est gardé ;
// un autre nom, ou un fichier qui n'est pas un paquet, est refusé.
func TestTeleversement(t *testing.T) {
	b := nouveauBanc(t)
	poster := func(nom string, contenu []byte) *httptest.ResponseRecorder {
		var corps bytes.Buffer
		mp := multipart.NewWriter(&corps)
		fw, _ := mp.CreateFormFile("paquet", nom)
		fw.Write(contenu)
		mp.Close()
		r := httptest.NewRequest("POST", "/settings/agent/upload", &corps)
		r.Header.Set("Content-Type", mp.FormDataContentType())
		r.Header.Set("Accept", "text/html")
		r.Header.Set("Accept-Language", "fr")
		r.AddCookie(b.cookies[admin.ID])
		w := httptest.NewRecorder()
		b.h.ServeHTTP(w, r)
		return w
	}
	if w := poster("relais-agent_0.5.2_amd64.deb", fauxDeb("0.5.2", "amd64")); w.Code != http.StatusSeeOther {
		t.Fatalf("téléversement : %d\n%s", w.Code, w.Body)
	}
	if b.compter(`SELECT COUNT(*) FROM majs_agent WHERE version = '0.5.2' AND arch = 'amd64' AND origine = 'televerse'`) != 1 {
		t.Error("paquet non gardé")
	}
	if w := poster("agent.deb", fauxDeb("0.5.2", "arm64")); w.Code != http.StatusBadRequest {
		t.Errorf("nom inattendu : %d", w.Code)
	}
	if w := poster("relais-agent_0.5.2_arm64.deb", []byte("pas un paquet")); w.Code != http.StatusBadRequest {
		t.Errorf("pas un paquet : %d", w.Code)
	}
	if w := poster("relais-agent_0.5.2_amd64.deb", fauxDeb("0.5.2", "autre")); w.Code != http.StatusConflict {
		t.Errorf("même version, autre contenu : %d", w.Code)
	}
	if n := b.compter(`SELECT COUNT(*) FROM majs_agent`); n != 1 {
		t.Errorf("%d paquets", n)
	}
}

// TestLancerParLaPage : le déploiement d'une version signée se lance avec
// l'élévation ; une version non signée est refusée.
func TestLancerParLaPage(t *testing.T) {
	b := pret(t)
	b.paquet("0.5.2", "arm64")
	b.connecter(4)
	if w := b.envoyer(admin, "POST", "/settings/agent/deploy", url.Values{"version": {"0.5.2"}}, true); w.Code != http.StatusBadRequest {
		t.Errorf("non signée : %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", "/settings/agent/deploy", url.Values{"version": {"0.5.1"}}, false); w.Code == http.StatusSeeOther {
		t.Error("lancement sans élévation")
	}
	if w := b.envoyer(admin, "POST", "/settings/agent/deploy", url.Values{"version": {"0.5.1"}}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("lancement : %d\n%s", w.Code, w.Body)
	}
	if got := b.servis(); len(got) != 1 {
		t.Errorf("envois : %v", got)
	}
}
