package majagent

import (
	"bytes"
	"context"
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

	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestPageAgentAdminSeul : les pages sont à l'admin ; Versions montre les
// versions disponibles et les paquets du hub, la carte Agent de la page
// Boîtiers la version de chaque boîtier.
func TestPageAgentAdminSeul(t *testing.T) {
	nouveauGitHub(t)
	b := pret(t)
	for _, p := range []string{"/settings/devices", "/settings/devices/versions"} {
		if w := b.envoyer(lea, "GET", p, nil, false); w.Code != http.StatusForbidden {
			t.Fatalf("technicienne %s : %d", p, w.Code)
		}
	}
	w := b.envoyer(admin, "GET", "/settings/devices/versions", nil, false)
	page := html.UnescapeString(w.Body.String())
	if w.Code != http.StatusOK {
		t.Fatalf("admin : %d\n%s", w.Code, page)
	}
	for _, attendu := range []string{"0.6.0-rc.1", "0.5.1", "armhf", "arm64", `href="/settings/devices"`, `class="on" href="/settings/devices"`,
		`action="/settings/agent/upload"`, `enctype="multipart/form-data"`} {
		if !strings.Contains(page, attendu) {
			t.Errorf("versions sans %q", attendu)
		}
	}
	if strings.Contains(page, "hub-0.5.1") {
		t.Error("Release du hub proposée")
	}
	w = b.envoyer(admin, "GET", "/settings/devices", nil, false)
	page = html.UnescapeString(w.Body.String())
	for _, attendu := range []string{"<h2>Agent", "Relais-13", "Relais-14", `href="/devices/13"`, `href="/settings/devices/versions"`} {
		if !strings.Contains(page, attendu) {
			t.Errorf("carte Agent sans %q", attendu)
		}
	}
	if strings.Contains(page, "Relais-15") {
		t.Error("boîtier révoqué affiché")
	}
}

// TestAvertissementReglages : NTP absent est un avertissement traduit à
// côté des réglages appliqués, pas une erreur.
func TestAvertissementReglages(t *testing.T) {
	nouveauGitHub(t)
	b := pret(t)
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET reglages_version = 1, reglages_appliques = 1, reglages_avertissement = 'ntp_absent' WHERE id = 13`); err != nil {
		t.Fatal(err)
	}
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/devices", nil, false).Body.String())
	if !strings.Contains(page, "Service NTP absent du boîtier : heure non synchronisée") || strings.Contains(page, "ntp_absent") ||
		!strings.Contains(page, `<span class="badge ok">v1</span>`) {
		t.Fatalf("avertissement NTP :\n%s", page)
	}
}

// TestAgentRedirige : l'ancienne page de l'agent mène à Réglages › Boîtiers.
func TestAgentRedirige(t *testing.T) {
	b := pret(t)
	w := b.envoyer(admin, "GET", "/settings/agent", nil, false)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings/devices" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestPolitiqueUnSeulChamp : la politique de mise à jour n'a qu'un champ,
// dans la carte Agent ; il s'enregistre seul. Déployer propose la dernière
// version signée.
func TestPolitiqueUnSeulChamp(t *testing.T) {
	b := pret(t)
	page := b.envoyer(admin, "GET", "/settings/devices", nil, false).Body.String()
	if n := strings.Count(page, `name="maj_agent"`); n != 1 {
		t.Fatalf("%d champs de politique", n)
	}
	agent := page[strings.Index(page, "<h2>Agent"):]
	for _, attendu := range []string{`name="maj_agent"`, `name="carte" value="agent"`, `<option value="auto" selected>`,
		`action="/settings/agent/deploy" data-elevation`, `name="version" value="0.5.1"`, "Déployer 0.5.1"} {
		if !strings.Contains(agent, attendu) {
			t.Errorf("carte Agent sans %q", attendu)
		}
	}
	if w := b.envoyer(admin, "POST", "/settings", url.Values{"carte": {"agent"}, "maj_agent": {"manuel"}}, false); w.Code != http.StatusSeeOther {
		t.Fatalf("politique : %d\n%s", w.Code, w.Body)
	}
	if p, _ := reglages.Politique(context.Background(), b.d); p != "manuel" {
		t.Errorf("politique %q", p)
	}
	page = b.envoyer(admin, "GET", "/settings/devices", nil, false).Body.String()
	if !strings.Contains(page, `<option value="manuel" selected>`) {
		t.Error("politique manuelle non affichée")
	}
}

// TestVersionsAgent : la page Versions est rangée sous Boîtiers ; ses
// refus s'y affichent.
func TestVersionsAgent(t *testing.T) {
	b := pret(t)
	page := b.envoyer(admin, "GET", "/settings/devices/versions", nil, false).Body.String()
	for _, attendu := range []string{`<a href="/settings/devices">`, "Versions de l&#39;agent", "Versions sur le hub", "Téléverser un paquet"} {
		if !strings.Contains(page, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	w := b.envoyer(admin, "POST", "/settings/agent/fetch", url.Values{"version": {"9.9.9"}}, false)
	if w.Code == http.StatusSeeOther || !strings.Contains(w.Body.String(), "Versions de l&#39;agent") {
		t.Errorf("refus hors de la page Versions : %d", w.Code)
	}
}

// TestSignerVersion : la signature d'une version demande l'élévation,
// sans phrase : le hub signe avec sa clé.
func TestSignerVersion(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCle()
	arm := b.paquet("0.5.2", "arm64")
	page := b.envoyer(admin, "GET", "/settings/devices/versions", nil, false).Body.String()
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
	if page := b.envoyer(admin, "GET", "/settings/devices/versions", nil, false).Body.String(); !strings.Contains(page, `name="phrase"`) {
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
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/devices/versions", nil, false).Body.String())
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
