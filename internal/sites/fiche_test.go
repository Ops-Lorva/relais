package sites

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// fichiersSite files into site 1 a sensitive configuration dropped by an
// execution (h-1, Relais-04) and a result at the root; into site 2, a
// file. Returns their identifiers.
func fichiersSite(t *testing.T, d *app.Deps) (config, resultat, autre int64) {
	t.Helper()
	ctx := context.Background()
	conf, err := bibliotheque.DossierSensibleDuSite(ctx, d, 1, bibliotheque.DossierConfigurations)
	if err != nil {
		t.Fatal(err)
	}
	racine, err := bibliotheque.RacineSite(ctx, d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if config, err = bibliotheque.AjouterFichier(ctx, d, conf, "sw-nord_2026-12-05_0212.cfg", strings.NewReader("hostname sw-nord"), 1); err != nil {
		t.Fatal(err)
	}
	if resultat, err = bibliotheque.AjouterFichier(ctx, d, racine, "scan_192.0.2.0-24.txt", strings.NewReader("ok"), 0); err != nil {
		t.Fatal(err)
	}
	racine2, err := bibliotheque.RacineSite(ctx, d, 2)
	if err != nil {
		t.Fatal(err)
	}
	if autre, err = bibliotheque.AjouterFichier(ctx, d, racine2, "est.txt", strings.NewReader("est"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO depots (execution_id, boitier_id, nom, fichier_id, recu_le) VALUES ('h-1', 4, 'running.cfg', ?, 0)`, config); err != nil {
		t.Fatal(err)
	}
	return config, resultat, autre
}

func TestApercuSite(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	if w := faire(t, mux, marcNord, "GET", "/sites/2", nil); w.Code != 404 {
		t.Errorf("autre site : code %d", w.Code)
	}
	b := faire(t, mux, admin, "GET", "/sites/2", nil).Body.String()
	for _, m := range []string{`<h1>Cabinet Est</h1>`, `aria-current="page">Aperçu`, `href="/sites/2/files"`, `href="/sites/2/access"`,
		"Relais-01", `href="/devices/1"`, `href="/sites/groups/1">Région Est</a>`, "Coordonnées", "Historique", `href="/sites/2/edit"`} {
		if !strings.Contains(b, m) {
			t.Errorf("aperçu : %q absent", m)
		}
	}
	b = faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	for _, m := range []string{"12 rue des Lilas", "Léa", "Baie au sous-sol", "Relais-04", "Relais-01", "depuis le"} {
		if !strings.Contains(b, m) {
			t.Errorf("aperçu technicien : %q absent", m)
		}
	}
	if strings.Contains(b, `href="/sites/1/edit"`) || strings.Contains(b, "/sites/groups/") {
		t.Error("technicien : lien d'admin")
	}
}

func TestFichiersDuSite(t *testing.T) {
	d, mux := preparer(t)
	config, resultat, autre := fichiersSite(t, d)
	b := faire(t, mux, marcNord, "GET", "/sites/1/files", nil).Body.String()
	for _, m := range []string{"sw-nord_2026-12-05_0212.cfg", "scan_192.0.2.0-24.txt", `aria-current="page">Fichiers`,
		"Configurations 1", "Résultats 1", ">Relais-04<", "Bruno", "Déposer un fichier"} {
		if !strings.Contains(b, m) {
			t.Errorf("fichiers : %q absent", m)
		}
	}
	if strings.Contains(b, "est.txt") {
		t.Error("fichier d'un autre site")
	}
	// Filters and search.
	b = faire(t, mux, marcNord, "GET", "/sites/1/files?d=configs", nil).Body.String()
	if !strings.Contains(b, "sw-nord_") || strings.Contains(b, "scan_192") {
		t.Errorf("filtre configurations :\n%s", b)
	}
	b = faire(t, mux, marcNord, "GET", "/sites/1/files?q=SCAN", nil).Body.String()
	if strings.Contains(b, "sw-nord_") || !strings.Contains(b, "scan_192") {
		t.Errorf("recherche :\n%s", b)
	}
	_ = config
	_ = resultat
	_ = autre
}

// TestFenetreDepot: "Déposer" opens a window (folder as segments, file);
// without a script, ?add=1 returns it open from the server. Whoever
// cannot upload has neither the button nor the window.
func TestFenetreDepot(t *testing.T) {
	_, mux := preparer(t)
	b := faire(t, mux, marcNord, "GET", "/sites/1/files", nil).Body.String()
	for _, m := range []string{`href="/sites/1/files?add=1" data-ouvre="deposer"`, `<dialog class="dlg" id="deposer" data-fenetre>`,
		`enctype="multipart/form-data" data-elevation-si="dossier=configs"`, `name="dossier" value="configs" checked>`, `type="file" name="fichier" required`} {
		if !strings.Contains(b, m) {
			t.Errorf("fenêtre de dépôt : %q absent", m)
		}
	}
	if b := faire(t, mux, marcNord, "GET", "/sites/1/files?add=1", nil).Body.String(); !strings.Contains(b, `<dialog class="dlg" id="deposer" data-fenetre open>`) {
		t.Error("?add=1 : fenêtre fermée")
	}
	sansDepot := droits.Technicien()
	delete(sansDepot, droits.FichiersSite)
	lectureNord := &app.Utilisateur{ID: 6, Nom: "Lou", Role: "technicien", Droits: sansDepot, Sites: []int64{1}}
	if b := faire(t, mux, lectureNord, "GET", "/sites/1/files?add=1", nil).Body.String(); strings.Contains(b, `id="deposer"`) || strings.Contains(b, "?add=1") {
		t.Error("dépôt proposé sans le droit")
	}
}

// TestFichiersCadenas: a file of a sensitive folder carries the padlock
// and can only be downloaded through a form under elevation; the others
// through a link.
func TestFichiersCadenas(t *testing.T) {
	d, mux := preparer(t)
	config, resultat, _ := fichiersSite(t, d)
	b := faire(t, mux, marcNord, "GET", "/sites/1/files", nil).Body.String()
	ligne := func(id int64) string {
		m := regexp.MustCompile(`(?s)<tr[^>]*data-sel="` + strconv.FormatInt(id, 10) + `".*?</tr>`).FindString(b)
		if m == "" {
			t.Fatalf("ligne %d absente :\n%s", id, b)
		}
		return m
	}
	c := ligne(config)
	if !strings.Contains(c, "#i-lock") || !strings.Contains(c, `action="/library/files/`+strconv.FormatInt(config, 10)+`/download" data-elevation`) {
		t.Errorf("configuration sans cadenas ni élévation :\n%s", c)
	}
	r := ligne(resultat)
	if strings.Contains(r, "#i-lock") || strings.Contains(r, "data-elevation") || !strings.Contains(r, `href="/library/files/`+strconv.FormatInt(resultat, 10)+`/download"`) {
		t.Errorf("résultat :\n%s", r)
	}
}

func TestFichiersAutreSite404(t *testing.T) {
	d, mux := preparer(t)
	config, _, autre := fichiersSite(t, d)
	for _, p := range []string{"/sites/2/files", "/sites/9/files", "/sites/abc/files", "/sites/1/files?f=" + strconv.FormatInt(autre, 10), "/sites/1/files?f=x"} {
		if w := faire(t, mux, marcNord, "GET", p, nil); w.Code != 404 {
			t.Errorf("%s : code %d", p, w.Code)
		}
	}
	if w := faire(t, mux, marcNord, "POST", "/sites/2/files/"+strconv.FormatInt(autre, 10)+"/send", url.Values{"boitier": {"1"}, "duree": {"2"}}); w.Code != 404 {
		t.Errorf("envoi depuis un autre site : %d", w.Code)
	}
	if w := faire(t, mux, admin, "POST", "/sites/2/files/"+strconv.FormatInt(config, 10)+"/send", url.Values{"boitier": {"1"}, "duree": {"2"}}); w.Code != 404 {
		t.Errorf("fichier du site 1 envoyé par le site 2 : %d", w.Code)
	}
}

func TestFichierEnEvidence(t *testing.T) {
	d, mux := preparer(t)
	config, resultat, _ := fichiersSite(t, d)
	// ?f= highlights the file, even outside the current filter.
	b := faire(t, mux, marcNord, "GET", "/sites/1/files?d=results&f="+strconv.FormatInt(config, 10), nil).Body.String()
	if !strings.Contains(b, `<tr class="sel" data-sel="`+strconv.FormatInt(config, 10)+`"`) {
		t.Errorf("fichier non mis en évidence :\n%s", b)
	}
	if strings.Contains(b, `<tr class="sel" data-sel="`+strconv.FormatInt(resultat, 10)+`"`) {
		t.Error("autre fichier en évidence")
	}
}

func TestLienExecutionDOrigine(t *testing.T) {
	d, mux := preparer(t)
	fichiersSite(t, d)
	if b := faire(t, mux, marcNord, "GET", "/sites/1/files", nil).Body.String(); !strings.Contains(b, `href="/executions/h-1"`) {
		t.Errorf("lien Sortie absent :\n%s", b)
	}
}

// poserFichier posts a file to /sites/{site}/files.
func poserFichier(t *testing.T, mux http.Handler, u *app.Utilisateur, site, dossier, nom, contenu string) *httptest.ResponseRecorder {
	t.Helper()
	return poserFichierEleve(t, mux, u, site, dossier, nom, contenu, true)
}

// poserFichierEleve posts a file, under elevation or not.
func poserFichierEleve(t *testing.T, mux http.Handler, u *app.Utilisateur, site, dossier, nom, contenu string, eleve bool) *httptest.ResponseRecorder {
	t.Helper()
	var corps bytes.Buffer
	m := multipart.NewWriter(&corps)
	m.WriteField("dossier", dossier)
	f, _ := m.CreateFormFile("fichier", nom)
	f.Write([]byte(contenu))
	m.Close()
	r := httptest.NewRequest("POST", "/sites/"+site+"/files", &corps)
	r.Header.Set("Content-Type", m.FormDataContentType())
	w := httptest.NewRecorder()
	r = apptest.EnLangue(apptest.ConnecterComme(r, u), "fr")
	if eleve {
		r = r.WithContext(auth.MarquerEleve(r.Context()))
	}
	r.Header.Set("Accept", "text/html")
	mux.ServeHTTP(w, r)
	return w
}

func TestDeposerFichier(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d) // Marc's account, author of the drops
	// Sensitive configurations folder: elevation required.
	if w := poserFichierEleve(t, mux, marcNord, "1", "configs", "sw-nord.cfg", "hostname sw-nord", false); w.Code != http.StatusForbidden {
		t.Errorf("configuration sans élévation : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom = 'sw-nord.cfg'`); n != 0 {
		t.Fatalf("configuration rangée sans élévation")
	}
	if w := poserFichier(t, mux, marcNord, "2", "results", "x.txt", "x"); w.Code != 404 {
		t.Errorf("autre site : %d", w.Code)
	}
	w := poserFichier(t, mux, marcNord, "1", "configs", "sw-nord.cfg", "hostname sw-nord")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/sites/1/files?f=") {
		t.Fatalf("dépôt : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	var sensible int
	d.DB.QueryRow(`SELECT o.sensible FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.nom = 'sw-nord.cfg' AND o.site_id = 1`).Scan(&sensible)
	if sensible != 1 {
		t.Error("configuration déposée hors du dossier sensible")
	}
	if w := poserFichier(t, mux, marcNord, "1", "results", "notes.txt", "n"); w.Code != http.StatusSeeOther {
		t.Fatalf("dépôt résultat : %d", w.Code)
	}
	var racine int
	d.DB.QueryRow(`SELECT o.parent_id IS NULL FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.nom = 'notes.txt'`).Scan(&racine)
	if racine != 1 {
		t.Error("résultat hors de la racine du site")
	}
	// Duplicate: page displayed again with a message.
	if w := poserFichier(t, mux, marcNord, "1", "results", "notes.txt", "n"); w.Code != http.StatusConflict {
		t.Errorf("doublon : %d", w.Code)
	}
}

func TestEnvoyerVers(t *testing.T) {
	d, mux := preparer(t)
	config, resultat, _ := fichiersSite(t, d)
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	// Panel: the site's boxes.
	b := faire(t, mux, marcNord, "GET", "/sites/1/files?side=send&f="+strconv.FormatInt(resultat, 10), nil).Body.String()
	for _, m := range []string{`class="drawer open"`, `action="/sites/1/files/` + strconv.FormatInt(resultat, 10) + `/send"`, `<option value="4">Relais-04</option>`} {
		if !strings.Contains(b, m) {
			t.Errorf("panneau d'envoi : %q absent", m)
		}
	}
	// Sensitive file: elevation required.
	if w := faire(t, mux, marcNord, "POST", "/sites/1/files/"+strconv.FormatInt(config, 10)+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}}); w.Code != http.StatusForbidden {
		t.Errorf("sensible sans élévation : %d", w.Code)
	}
	w := faire(t, mux, marcNord, "POST", "/sites/1/files/"+strconv.FormatInt(resultat, 10)+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/files?f="+strconv.FormatInt(resultat, 10) {
		t.Fatalf("envoi : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM transferts WHERE fichier_id = ? AND boitier_id = 4`, resultat); n != 1 {
		t.Errorf("%d transfert(s)", n)
	}
	if w := faire(t, mux, marcNord, "POST", "/sites/1/files/"+strconv.FormatInt(resultat, 10)+"/send", url.Values{"boitier": {"4"}, "duree": {"5"}}); w.Code != http.StatusBadRequest {
		t.Errorf("durée hors liste : %d", w.Code)
	}
}

// TestDeposerPlan: an image is uploaded into the site's Plans folder,
// without elevation, can be filtered and is shown in the browser.
func TestDeposerPlan(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	w := poserFichierEleve(t, mux, marcNord, "1", "plans", "etage-1.png", "\x89PNG", false)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("dépôt d'un plan : %d\n%s", w.Code, w.Body)
	}
	var nom string
	var sensible, sousRacine int
	var id int64
	d.DB.QueryRow(`SELECT f.id, o.nom, o.sensible, (SELECT p.parent_id IS NULL FROM dossiers p WHERE p.id = o.parent_id)
		FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.nom = 'etage-1.png' AND o.site_id = 1`).Scan(&id, &nom, &sensible, &sousRacine)
	if nom != bibliotheque.DossierPlans || sensible != 0 || sousRacine != 1 {
		t.Fatalf("plan rangé dans %q (sensible %d, sous la racine %d)", nom, sensible, sousRacine)
	}
	if w := poserFichier(t, mux, marcNord, "1", "results", "notes.txt", "n"); w.Code != http.StatusSeeOther {
		t.Fatalf("dépôt résultat : %d", w.Code)
	}
	b := faire(t, mux, marcNord, "GET", "/sites/1/files?d=plans", nil).Body.String()
	voir := `href="/library/files/` + strconv.FormatInt(id, 10) + `/download?view=1"`
	for _, m := range []string{"etage-1.png", voir, `aria-pressed="true">Documentation 1</a>`, `name="dossier" value="plans" checked>`} {
		if !strings.Contains(b, m) {
			t.Errorf("%q absent du filtre Plans :\n%s", m, b)
		}
	}
	if strings.Contains(b, "notes.txt") {
		t.Error("un résultat paraît sous le filtre Plans")
	}
	if b := faire(t, mux, marcNord, "GET", "/sites/1/files?d=results", nil).Body.String(); strings.Contains(b, "etage-1.png") || !strings.Contains(b, "notes.txt") {
		t.Error("le plan compte parmi les résultats")
	}
}

// TestApercuJaugeDHCP: on the overview, the gauge's segments say what they
// count; a free DHCP range is not load.
func TestApercuJaugeDHCP(t *testing.T) {
	d, mux := preparer(t)
	if _, err := d.DB.Exec(`INSERT INTO site_reseaux (site_id, nom, sous_reseau, dhcp_debut, dhcp_fin, cree_le, modifie_le)
		VALUES (1, 'Bureaux', '10.60.0.0/24', '10.60.0.100', '10.60.0.199', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	b := faire(t, mux, admin, "GET", "/sites/1", nil).Body.String()
	for _, m := range []string{`<i class="dhcp" title="100 en DHCP"`, `<span class="mono num">0 %</span>`} {
		if !strings.Contains(b, m) {
			t.Errorf("aperçu : %q absent", m)
		}
	}
}

// TestFichiersSansDroit: without fichiers.site, the Files tab is neither
// shown nor served, and nothing is dropped nor sent from it.
func TestFichiersSansDroit(t *testing.T) {
	d, mux := preparer(t)
	_, resultat, _ := fichiersSite(t, d)
	sans := droits.Technicien()
	delete(sans, droits.FichiersSite)
	lou := &app.Utilisateur{ID: 6, Nom: "Lou", Role: "technicien", Droits: sans, Sites: []int64{1}}
	if b := faire(t, mux, lou, "GET", "/sites/1", nil).Body.String(); strings.Contains(b, `href="/sites/1/files"`) {
		t.Error("onglet Fichiers affiché sans le droit")
	}
	if b := faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String(); !strings.Contains(b, `href="/sites/1/files"`) {
		t.Error("onglet Fichiers absent avec le droit")
	}
	for _, p := range []string{"/sites/1/files", "/sites/1/files?f=" + strconv.FormatInt(resultat, 10)} {
		if w := faire(t, mux, lou, "GET", p, nil); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "scan_192.0.2.0-24.txt") {
			t.Errorf("%s : %d", p, w.Code)
		}
	}
	if w := faire(t, mux, lou, "POST", "/sites/1/files/"+strconv.FormatInt(resultat, 10)+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}}); w.Code != http.StatusForbidden {
		t.Errorf("envoi : %d", w.Code)
	}
	if w := poserFichier(t, mux, lou, "1", "", "notes.txt", "x"); w.Code != http.StatusForbidden {
		t.Errorf("dépôt : %d", w.Code)
	}
}
