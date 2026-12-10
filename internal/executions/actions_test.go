package executions

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// actions returns the actions of box 1's Terminal tab for u, adresse =
// path and parameters of the page.
func (b *banc) actions(u *app.Utilisateur, adresse string) Actions {
	b.t.Helper()
	r := httptest.NewRequest(http.MethodGet, adresse, nil)
	r.SetPathValue("id", "1")
	r = apptest.ConnecterComme(r, u)
	r = r.WithContext(i18n.AvecLangue(r.Context(), "fr"))
	a, err := ActionsDuTerminal(r, b.d, 1, r.URL.Query().Get("c"))
	if err != nil {
		b.t.Fatal(err)
	}
	return a
}

// libererFlash adds the liberer_flash checkbox to the update script.
func (b *banc) libererFlash() {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE scripts SET manifeste = ? WHERE id = ?`, strings.Replace(manifestes[scriptMaj], "executable: run.sh\n",
		"  - id: liberer_flash\n    type: case\n    libelle: Supprimer les images inactives si la place manque\nexecutable: run.sh\n", 1), scriptMaj); err != nil {
		b.t.Fatal(err)
	}
}

// TestSauvegarderLanceLeRole: "Sauvegarder la configuration" launches the
// sauvegarde-config role script on the terminal's connection, under
// elevation, and leads to the execution's tracking page.
func TestSauvegarderLanceLeRole(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin", "secret")
	a := b.actions(lea, "/devices/1/terminal?c=console1")
	if !strings.Contains(string(a.Barre), `href="/devices/1/terminal?c=console1&amp;side=save"`) {
		t.Fatalf("barre : %s", a.Barre)
	}
	a = b.actions(lea, "/devices/1/terminal?c=console1&side=save")
	for _, m := range []string{`action="/devices/1/terminal/save?c=console1"`, `name="acces"`, "Clinique Nord › Fichiers › Configurations", "data-elevation"} {
		if !strings.Contains(string(a.Panneau), m) {
			t.Errorf("panneau sans %q", m)
		}
	}
	if strings.Contains(string(a.Panneau), `name="_connexion"`) {
		t.Error("connexion modifiable dans le panneau")
	}
	// Without elevation: refused.
	if w := poster(b.hubSession(b.session(lea.ID, "totp")), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	w := poster(b.hub(lea), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}, "_connexion": {"ssh:203.0.113.9"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	id, ok := strings.CutPrefix(w.Header().Get("Location"), "/executions/")
	if !ok || !agentproto.IDExecutionValide(id) {
		t.Fatalf("retour %q", w.Header().Get("Location"))
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].Script.Slug != "sauvegarde" || l[0].Connexion != "console:console1" || l[0].ID != id {
		t.Fatalf("lancement %+v", l)
	}
}

// TestSauvegarderSansScriptDeRole: without a role script published to the
// box, the button is disabled and the action refused.
func TestSauvegarderSansScriptDeRole(t *testing.T) {
	b := nouveauBanc(t)
	a := b.actions(lea, "/devices/1/terminal?c=console1")
	if !strings.Contains(string(a.Barre), `aria-disabled="true"`) || strings.Contains(string(a.Barre), "side=save") {
		t.Fatalf("barre : %s", a.Barre)
	}
	if w := poster(b.hub(lea), "/devices/1/terminal/save?c=console1", url.Values{}); w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
}

// TestIOSScriptsAImage: "Mettre à jour l'IOS" offers the scripts
// published to the box that have an image parameter of file type.
func TestIOSScriptsAImage(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard, scriptMaj)
	a := b.actions(lea, "/devices/1/terminal?c=console1&side=ios")
	p := string(a.Panneau)
	for _, m := range []string{`action="/devices/1/terminal/ios?c=console1&amp;s=12"`, `name="image"`, "Mettre à jour l&#39;IOS · Console 1"} {
		if !strings.Contains(p, m) {
			t.Errorf("panneau sans %q", m)
		}
	}
	if strings.Contains(p, "Sauvegarde") {
		t.Error("script sans image proposé")
	}
	// Script chosen outside the list: refused.
	if w := poster(b.hub(lea), "/devices/1/terminal/ios?c=console1&s=11", url.Values{}); w.Code != http.StatusNotFound {
		t.Fatalf("s hors liste : %d", w.Code)
	}
}

// TestIOSCaseLibererFlash: the "Supprimer les images inactives si la
// place manque" checkbox comes from the manifest and goes with the
// launch.
func TestIOSCaseLibererFlash(t *testing.T) {
	b := nouveauBanc(t)
	b.libererFlash()
	b.publierTous(scriptMaj)
	p := string(b.actions(lea, "/devices/1/terminal?c=console1&side=ios").Panneau)
	if !strings.Contains(p, `type="checkbox" name="liberer_flash"`) || !strings.Contains(p, "Supprimer les images inactives si la place manque") {
		t.Fatalf("panneau : %s", p)
	}
}

// TestSaisieManuellePliee: in the panel, the credential is chosen; the
// manual entry stays folded under "Saisir à la main".
func TestSaisieManuellePliee(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	b.identifiant("admin-nord", "site", 1, nil, nil, "admin", "secret")
	p := string(b.actions(lea, "/devices/1/terminal?c=console1&side=save").Panneau)
	i, j := strings.Index(p, "<details class=\"plus\"><summary class=\"btn sm\">Saisir à la main</summary>"), strings.Index(p, `name="acces__user"`)
	if i < 0 || j < i || !strings.Contains(p[j:], "</details>") || strings.Index(p, `name="acces"`) > i {
		t.Fatalf("panneau : %s", p)
	}
}

// TestLancerFormulaireSurConnexion: "Lancer un script" lists the
// connection's scripts, then the script's form, connection fixed by the
// terminal.
func TestLancerFormulaireSurConnexion(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	p := string(b.actions(lea, "/devices/1/terminal?c=console2&side=run").Panneau)
	if !strings.Contains(p, "Sauvegarde") || !strings.Contains(p, `href="/devices/1/terminal?c=console2&amp;s=11&amp;side=form"`) || strings.Contains(p, "Diagnostic") {
		t.Fatalf("liste : %s", p)
	}
	// On the shell: the scripts without a connection.
	if p := string(b.actions(lea, "/devices/1/terminal?c=shell&side=run").Panneau); !strings.Contains(p, "Diagnostic") || strings.Contains(p, "Sauvegarde") {
		t.Fatalf("shell : %s", p)
	}
	// Search.
	if p := string(b.actions(lea, "/devices/1/terminal?c=shell&side=run&q=ports").Panneau); !strings.Contains(p, "Ports") || strings.Contains(p, "Diagnostic") {
		t.Fatalf("recherche : %s", p)
	}
	p = string(b.actions(lea, "/devices/1/terminal?c=console2&side=form&s=11").Panneau)
	if !strings.Contains(p, `action="/devices/1/terminal/run?c=console2&amp;s=11"`) || !strings.Contains(p, `name="acces"`) || strings.Contains(p, `name="_connexion"`) {
		t.Fatalf("formulaire : %s", p)
	}
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin", "secret")
	w := poster(b.hub(lea), "/devices/1/terminal/run?c=console2&s=11", url.Values{"acces": {fmt.Sprint(g)}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].Connexion != "console:console2" || w.Header().Get("Location") != "/executions/"+l[0].ID {
		t.Fatalf("lancement %+v", l)
	}
	// Credential outside the box's vault: refused, without a launch.
	if w := poster(b.hub(lea), "/devices/1/terminal/run?c=console2&s=11", url.Values{"acces": {"999999"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("incomplet : %d", w.Code)
	}
}

// TestLancerUneLigneParScript: two signed versions of a script, a single
// row, the highest version.
func TestLancerUneLigneParScript(t *testing.T) {
	b := nouveauBanc(t)
	for id, v := range map[int64]string{30: "10.0.0", 31: "3.0.0"} {
		if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) SELECT ?, slug, nom, ?, public, besoin, manifeste, etat FROM scripts WHERE id = ?`, id, v, scriptSauvegard); err != nil {
			t.Fatal(err)
		}
		if _, err := b.d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			SELECT type, ?, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille FROM signatures WHERE type = 'script' AND objet_id = ?`, id, scriptSauvegard); err != nil {
			t.Fatal(err)
		}
	}
	p := string(b.actions(lea, "/devices/1/terminal?c=console2&side=run").Panneau)
	if n := strings.Count(p, ">Sauvegarde<"); n != 1 || !strings.Contains(p, "s=30&amp;side=form") {
		t.Fatalf("%d lignes : %s", n, p)
	}
}

// TestPreparerPourLeClientPrerempli: a customer-public script is prepared
// for the customer, box, connection and script prefilled.
func TestPreparerPourLeClientPrerempli(t *testing.T) {
	b := nouveauBanc(t)
	p := string(b.actions(lea, "/devices/1/terminal?c=shell&side=form&s=10").Panneau)
	if !strings.Contains(p, `href="/operations/new?boitier=1&amp;script=10"`) {
		t.Fatalf("shell : %s", p)
	}
	b.publierTous(scriptMaj)
	p = string(b.actions(lea, "/devices/1/terminal?c=console1&side=ios").Panneau)
	if strings.Contains(p, "/operations/new") {
		t.Error("script technicien préparé pour le client")
	}
	b.d.DB.Exec(`UPDATE scripts SET public = 'client', manifeste = replace(manifeste, 'public: technicien', 'public: client') WHERE id = ?`, scriptMaj)
	p = string(b.actions(lea, "/devices/1/terminal?c=console1&side=ios").Panneau)
	if !strings.Contains(p, `href="/operations/new?boitier=1&amp;connexion=console%3Aconsole1&amp;script=12"`) {
		t.Fatalf("ios : %s", p)
	}
}

// TestIdentifiantConnexionNonDeclareeRefuse: an action only targets a
// connection of the box; an undeclared (or removed) address is refused,
// whatever the form posts.
func TestIdentifiantConnexionNonDeclareeRefuse(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin", "secret")
	for _, c := range []string{"ssh:203.0.113.9", "telnet:192.0.2.2", "console9", "", "shell"} {
		w := poster(b.hub(lea), "/devices/1/terminal/save?c="+url.QueryEscape(c), url.Values{"acces": {fmt.Sprint(g)}})
		if w.Code != http.StatusNotFound {
			t.Errorf("c=%q : %d", c, w.Code)
		}
	}
	// Declared address: allowed.
	if w := poster(b.hub(lea), "/devices/1/terminal/save?c=ssh%3A192.0.2.2", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("déclarée : %d %s", w.Code, w.Body)
	}
	// Other site: 404.
	if w := poster(b.hub(marc), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusNotFound {
		t.Fatalf("autre site : %d", w.Code)
	}
	if n := len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)); n != 1 {
		t.Fatalf("%d lancements", n)
	}
}

// TestParametresSideSInjection: hostile side, s and c never come out; the
// search q only comes out escaped, in its field.
func TestParametresSideSInjection(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	for _, charge := range []string{`"><img src=x onerror=alert(1)>`, `'><svg onload=alert(1)>`, `javascript:alert(1)`} {
		for _, p := range []string{"side", "s", "q", "c"} {
			a := b.actions(lea, "/devices/1/terminal?side=run&c=console1&"+p+"="+url.QueryEscape(charge))
			tout := string(a.Barre) + string(a.Panneau)
			interdits := []string{"onerror", "onload", "javascript:", "&lt;img", "&lt;svg"}
			if p == "q" {
				interdits = []string{"<img", "<svg onload", "alert(1)>", `href="javascript`}
			}
			for _, x := range interdits {
				if strings.Contains(tout, x) {
					t.Errorf("%s=%q : %q ressort", p, charge, x)
				}
			}
		}
	}
}

// TestRefusRemontreLeTerminal: a refused launch shows the plugged-in
// Terminal tab again, panel reopened on the form with its error.
func TestRefusRemontreLeTerminal(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous()
	var vu Actions
	var code int
	BrancherTerminal(b.d, func(w http.ResponseWriter, r *http.Request, a Actions, c int, message string) {
		vu, code = a, c
		w.WriteHeader(c)
	})
	w := poster(b.hub(lea), "/devices/1/terminal/run?c=console2&s=11", url.Values{"acces": {"999999"}})
	if w.Code != http.StatusUnprocessableEntity || code != http.StatusUnprocessableEntity {
		t.Fatalf("%d %d", w.Code, code)
	}
	p := string(vu.Panneau)
	if !vu.Formulaire || !strings.Contains(p, `action="/devices/1/terminal/run?c=console2&amp;s=11"`) || !strings.Contains(p, `badge ko`) || vu.Barre == "" {
		t.Fatalf("panneau %q", p)
	}
}
