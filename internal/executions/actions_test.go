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

// actions rend les actions de l'onglet Terminal du boîtier 1 pour u,
// adresse = chemin et paramètres de la page.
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

// libererFlash ajoute au script de mise à jour la case liberer_flash.
func (b *banc) libererFlash() {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE scripts SET manifeste = ? WHERE id = ?`, strings.Replace(manifestes[scriptMaj], "executable: run.sh\n",
		"  - id: liberer_flash\n    type: case\n    libelle: Supprimer les images inactives si la place manque\nexecutable: run.sh\n", 1), scriptMaj); err != nil {
		b.t.Fatal(err)
	}
}

// TestSauvegarderLanceLeRole : « Sauvegarder la configuration » lance le
// script de rôle sauvegarde-config sur la connexion du terminal, sous
// élévation, et revient au terminal avec la ligne de résultat.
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
	// Sans élévation : refusé.
	if w := poster(b.hubSession(b.session(lea.ID, "totp")), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	w := poster(b.hub(lea), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}, "_connexion": {"ssh:203.0.113.9"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if loc.Path != "/devices/1/terminal" || loc.Query().Get("c") != "console1" || !agentproto.IDExecutionValide(loc.Query().Get("exec")) {
		t.Fatalf("retour %q", w.Header().Get("Location"))
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].Script.Slug != "sauvegarde" || l[0].Connexion != "console:console1" || l[0].ID != loc.Query().Get("exec") {
		t.Fatalf("lancement %+v", l)
	}
}

// TestSauvegarderSansScriptDeRole : sans script de rôle publié vers le
// boîtier, le bouton est désactivé et l'action refusée.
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

// TestIOSScriptsAImage : « Mettre à jour l'IOS » propose les scripts
// publiés vers le boîtier qui ont un paramètre image de type fichier.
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
	// Script choisi hors de la liste : refusé.
	if w := poster(b.hub(lea), "/devices/1/terminal/ios?c=console1&s=11", url.Values{}); w.Code != http.StatusNotFound {
		t.Fatalf("s hors liste : %d", w.Code)
	}
}

// TestIOSCaseLibererFlash : la case « Supprimer les images inactives si la
// place manque » vient du manifeste et part avec le lancement.
func TestIOSCaseLibererFlash(t *testing.T) {
	b := nouveauBanc(t)
	b.libererFlash()
	b.publierTous(scriptMaj)
	p := string(b.actions(lea, "/devices/1/terminal?c=console1&side=ios").Panneau)
	if !strings.Contains(p, `type="checkbox" name="liberer_flash"`) || !strings.Contains(p, "Supprimer les images inactives si la place manque") {
		t.Fatalf("panneau : %s", p)
	}
}

// TestSaisieManuellePliee : dans le panneau, l'identifiant se choisit ; la
// saisie à la main reste repliée sous « Saisir à la main ».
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

// TestLancerFormulaireSurConnexion : « Lancer un script » liste les
// scripts de la connexion, puis le formulaire du script, connexion fixée
// par le terminal.
func TestLancerFormulaireSurConnexion(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	p := string(b.actions(lea, "/devices/1/terminal?c=console2&side=run").Panneau)
	if !strings.Contains(p, "Sauvegarde") || !strings.Contains(p, `href="/devices/1/terminal?c=console2&amp;s=11&amp;side=form"`) || strings.Contains(p, "Diagnostic") {
		t.Fatalf("liste : %s", p)
	}
	// Sur le shell : les scripts sans connexion.
	if p := string(b.actions(lea, "/devices/1/terminal?c=shell&side=run").Panneau); !strings.Contains(p, "Diagnostic") || strings.Contains(p, "Sauvegarde") {
		t.Fatalf("shell : %s", p)
	}
	// Recherche.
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
	if len(l) != 1 || l[0].Connexion != "console:console2" {
		t.Fatalf("lancement %+v", l)
	}
	// Identifiant hors du coffre du boîtier : refusé, sans lancement.
	if w := poster(b.hub(lea), "/devices/1/terminal/run?c=console2&s=11", url.Values{"acces": {"999999"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("incomplet : %d", w.Code)
	}
}

// TestLancerUneLigneParScript : deux versions signées d'un script, une
// seule ligne, la plus haute version.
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

// TestPreparerPourLeClientPrerempli : un script public client se prépare
// pour le client, boîtier, connexion et script préremplis.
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

// TestIdentifiantConnexionNonDeclareeRefuse : une action ne vise qu'une
// connexion du boîtier ; une adresse non déclarée (ou retirée) est
// refusée, quoi que poste le formulaire.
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
	// Adresse déclarée : permise.
	if w := poster(b.hub(lea), "/devices/1/terminal/save?c=ssh%3A192.0.2.2", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("déclarée : %d %s", w.Code, w.Body)
	}
	// Autre site : 404.
	if w := poster(b.hub(marc), "/devices/1/terminal/save?c=console1", url.Values{"acces": {fmt.Sprint(g)}}); w.Code != http.StatusNotFound {
		t.Fatalf("autre site : %d", w.Code)
	}
	if n := len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)); n != 1 {
		t.Fatalf("%d lancements", n)
	}
}

// TestResultatFichierDuSite : la ligne de résultat d'une sauvegarde dit le
// fichier rangé dans le site et y mène ; Télécharger passe par
// l'élévation.
func TestResultatFichierDuSite(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	for _, q := range []string{
		`INSERT INTO dossiers (id, nom, site_id, sensible) VALUES (40, 'Configurations', 1, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille) VALUES (41, 40, 'sw-coeur_2026-12-05_0212.cfg', 10)`,
		`INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, origine, etat, debut, fin, connexion, lance_par)
			VALUES ('ex-1', 1, 1, 11, 'sauvegarde', '2.0.0', 'hub', 'ok', 100, 110, 'console:console1', 1)`,
		`INSERT INTO depots (execution_id, boitier_id, nom, type, fichier_id, recu_le) VALUES ('ex-1', 1, 'running.cfg', 'running', 41, 105)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	r := string(b.actions(lea, "/devices/1/terminal?c=console1&exec=ex-1").Resultat)
	for _, m := range []string{"sw-coeur_2026-12-05_0212.cfg", `href="/sites/1/files?f=41"`, "Fichiers de Clinique Nord", `action="/library/files/41/download"`, "data-elevation", `href="/devices/1/terminal?c=console1"`} {
		if !strings.Contains(r, m) {
			t.Errorf("résultat sans %q : %s", m, r)
		}
	}
	// Exécution d'un autre boîtier ou inconnue : pas de ligne.
	b.d.DB.Exec(`UPDATE executions SET boitier_id = 2 WHERE id = 'ex-1'`)
	if r := b.actions(lea, "/devices/1/terminal?c=console1&exec=ex-1").Resultat; r != "" {
		t.Fatalf("autre boîtier : %s", r)
	}
	// En cours : suivie par le flux, Suivre.
	b.d.DB.Exec(`UPDATE executions SET boitier_id = 1, etat = 'encours', fin = NULL WHERE id = 'ex-1'`)
	r = string(b.actions(lea, "/devices/1/terminal?c=console1&exec=ex-1").Resultat)
	if !strings.Contains(r, `data-suivi="/executions/ex-1/events"`) || !strings.Contains(r, `href="/executions/ex-1"`) {
		t.Fatalf("en cours : %s", r)
	}
}

// TestParametresSideSInjection : side, s, exec et c hostiles ne
// ressortent jamais ; la recherche q ressort seulement échappée, dans son
// champ.
func TestParametresSideSInjection(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	for _, charge := range []string{`"><img src=x onerror=alert(1)>`, `'><svg onload=alert(1)>`, `javascript:alert(1)`} {
		for _, p := range []string{"side", "s", "q", "exec", "c"} {
			a := b.actions(lea, "/devices/1/terminal?side=run&c=console1&"+p+"="+url.QueryEscape(charge))
			tout := string(a.Barre) + string(a.Panneau) + string(a.Resultat)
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

// TestRefusRemontreLeTerminal : un lancement refusé remontre l'onglet
// Terminal branché, panneau rouvert sur le formulaire avec son erreur.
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
