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

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestPageAgentAdminSeul: the pages are for the admin; Versions shows the
// available versions and the hub's packages, the Agent card of the
// Boîtiers page the version of each box.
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

// TestAvertissementReglages: missing NTP is a translated warning next to
// the applied settings, not an error.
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

// TestAgentRedirige: the agent's old page leads to Réglages › Boîtiers.
func TestAgentRedirige(t *testing.T) {
	b := pret(t)
	w := b.envoyer(admin, "GET", "/settings/agent", nil, false)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings/devices" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestPolitiqueUnSeulChamp: the update policy has only one field, in the
// Agent card; it is saved alone. Déployer offers the last signed version.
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

// TestVersionsAgent: the Versions page is filed under Boîtiers; its
// refusals are displayed there.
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

// TestSignerVersion: signing a version requires elevation, without a
// passphrase: the hub signs with its key.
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

// TestSignerVersionClePhrase: a key encrypted by passphrase (before the
// master key) signs with its passphrase; a wrong passphrase signs
// nothing.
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

// TestTeleversement: a .deb named like those of the Release is kept;
// another name, or a file that is not a package, is refused.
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

// TestLancerParLaPage: the deployment of a signed version is launched
// with elevation; an unsigned version is refused.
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

// TestCarteIssueAncienne: a deployment's outcome does not stay the state
// of a box that then reports the targeted version or more recent (updated
// by APT, outside the deployment); it stays for whoever did not move, and
// a "more recent" set-aside stays true.
func TestCarteIssueAncienne(t *testing.T) {
	nouveauGitHub(t)
	b := pret(t)
	b.connecter(4, 5, 6)
	dep := b.lancer("0.5.1")
	b.etat(4, agentproto.MajRetour, "0.5.0", "pas sain en 120 s")
	if b.etatDe(dep, 4) != agentproto.MajRetour {
		t.Fatal("retour non noté")
	}
	if _, err := b.d.DB.Exec(`UPDATE deploiement_boitiers SET etat = ?, raison = ? WHERE deploiement_id = ? AND boitier_id = 5`,
		agentproto.MajRetour, "pas sain en 120 s", dep); err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.DB.Exec(`UPDATE deploiement_boitiers SET etat = ?, raison = ? WHERE deploiement_id = ? AND boitier_id = 6`,
		EtatIgnore, RaisonPlusRecent, dep); err != nil {
		t.Fatal(err)
	}
	// Relais-4 moves to 0.5.2 by APT, Relais-6 was already running more
	// recent.
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET version_agent = CASE id WHEN 4 THEN '0.5.2' ELSE '0.6.0' END WHERE id IN (4, 6)`); err != nil {
		t.Fatal(err)
	}
	f, err := b.s.donneesCarte(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	etats := map[int64][2]string{}
	for _, x := range f.Boitiers {
		etats[x.ID] = [2]string{x.Etat, x.Raison}
	}
	if e := etats[4]; e != [2]string{} {
		t.Errorf("Relais-4 en 0.5.2 : issue du déploiement 0.5.1 gardée : %v", e)
	}
	if e := etats[5]; e[0] != agentproto.MajRetour {
		t.Errorf("Relais-5 resté en 0.5.0 : %v", e)
	}
	if e := etats[6]; e != [2]string{EtatIgnore, RaisonPlusRecent} {
		t.Errorf("Relais-6 plus récent : %v", e)
	}
	// Same version as the targeted one: the failure no longer counts.
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.1' WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	if f, err = b.s.donneesCarte(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, x := range f.Boitiers {
		if x.ID == 4 && x.Etat != "" {
			t.Errorf("Relais-4 en 0.5.1 : %q", x.Etat)
		}
	}
	page := html.UnescapeString(b.envoyer(admin, "GET", "/settings/devices", nil, false).Body.String())
	if n := strings.Count(page, "Revenu à la version précédente"); n != 1 {
		t.Errorf("%d « Revenu à la version précédente », 1 attendu (Relais-5)", n)
	}
}
