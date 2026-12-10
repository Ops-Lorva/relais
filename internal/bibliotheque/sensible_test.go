package bibliotheque

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Sensitive folders (a site's Configurations): their files are neither
// downloaded nor sent without elevation, and each access is logged. The
// library no longer shows the sites' tree; a technician of the site drops
// into the folders of their site.

// configEssai is the content of a saved test configuration.
const configEssai = "hostname sw-acces-01\nenable secret 5 $1$abcd$Essai\n"

// sessionWeb opens a full web session of u, opened by TOTP (a sensitive
// action then requires an elevation token), and returns the router behind
// the authentication middleware with the cookie.
func sessionWeb(t *testing.T, d *app.Deps, mux http.Handler, u *app.Utilisateur) (http.Handler, *http.Cookie) {
	t.Helper()
	jeton := "session-" + u.Nom + "-" + id(u.ID)
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), u.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return auth.Middleware(d, mux), &http.Cookie{Name: "relais_session", Value: jeton}
}

// eleve returns a valid elevation token for the cookie's session.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := "elevation-" + c.Value
	if _, err := d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

// requete serves r through h, with the session cookie.
func requete(h http.Handler, r *http.Request, c *http.Cookie) *httptest.ResponseRecorder {
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// configSensible files a configuration in site 1's Configurations folder
// and returns the folder and the file.
func configSensible(t *testing.T, d *app.Deps) (dossierID, fichierID int64) {
	t.Helper()
	ctx := context.Background()
	dossierID, err := DossierSensibleDuSite(ctx, d, 1, "Configurations")
	if err != nil {
		t.Fatal(err)
	}
	fichierID, err = AjouterFichier(ctx, d, dossierID, "sw-acces-01_2026-12-05_0930.cfg", strings.NewReader(configEssai), 0)
	if err != nil {
		t.Fatal(err)
	}
	return dossierID, fichierID
}

func TestDossierSensibleIdempotent(t *testing.T) {
	d, _, g := preparerGarde(t)
	ctx := context.Background()
	a, err := DossierSensibleDuSite(ctx, d, 1, "Configurations")
	if err != nil {
		t.Fatal(err)
	}
	b, err := DossierSensibleDuSite(ctx, d, 1, "Configurations")
	if err != nil || a != b {
		t.Fatalf("second appel : %d %d %v", a, b, err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id = ? AND site_id = 1 AND nom = 'Configurations' AND sensible = 1`,
		a, g.racine1); n != 1 {
		t.Fatalf("dossier %d : pas sous la racine du site 1, ou pas sensible", a)
	}
	// A site without a tree: its root is created with the folder.
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0)`); err != nil {
		t.Fatal(err)
	}
	c, err := DossierSensibleDuSite(ctx, d, 3, "Configurations")
	if err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers c JOIN dossiers r ON r.id = c.parent_id
		WHERE c.id = ? AND c.sensible = 1 AND r.parent_id IS NULL AND r.site_id = 3 AND r.nom = ''`, c); n != 1 {
		t.Fatalf("site 3 : dossier %d mal placé", c)
	}
	if _, err := DossierSensibleDuSite(ctx, d, 99, "Configurations"); err == nil {
		t.Error("site inconnu accepté")
	}
	// A folder of the same name created by hand becomes sensitive, without a
	// duplicate.
	manuel := dossier(t, d, &g.racine2, "Configurations")
	if x, err := DossierSensibleDuSite(ctx, d, 2, "Configurations"); err != nil || x != manuel {
		t.Fatalf("dossier existant : %d %v (attendu %d)", x, err, manuel)
	}
	if n := compter(t, d, `SELECT sensible FROM dossiers WHERE id = ?`, manuel); n != 1 {
		t.Error("dossier existant non marqué sensible")
	}

	// Configurations without a site: under the results folder, sensitive.
	r1, err := DossierResultatsSensible(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := DossierResultatsSensible(ctx, d)
	if err != nil || r1 != r2 {
		t.Fatalf("résultats : %d %d %v", r1, r2, err)
	}
	resultats, err := DossierResultats(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id = ? AND site_id IS NULL AND sensible = 1`, r1, resultats); n != 1 {
		t.Fatalf("dossier %d : pas sous Résultats, ou pas sensible", r1)
	}
	if n := compter(t, d, `SELECT sensible FROM dossiers WHERE id = ?`, resultats); n != 0 {
		t.Error("le dossier des résultats lui-même est devenu sensible")
	}
}

func TestSensible(t *testing.T) {
	d, _, g := preparerGarde(t)
	ctx := context.Background()
	dos, f := configSensible(t, d)
	sous := dossier(t, d, &dos, "Anciennes")
	f2, err := AjouterFichier(ctx, d, sous, "vieille.cfg", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatal(err)
	}
	for fichier, attendu := range map[int64]bool{f: true, f2: true, g.fichier1: false, g.fichier2: false} {
		if s, err := Sensible(ctx, d, fichier); err != nil || s != attendu {
			t.Errorf("fichier %d : %v %v, attendu %v", fichier, s, err, attendu)
		}
	}
	if _, err := Sensible(ctx, d, 999); err == nil {
		t.Error("fichier inconnu")
	}
}

// journalSensible returns the details of the action's log lines.
func journalSensible(t *testing.T, d *app.Deps, action string) []string {
	t.Helper()
	rows, err := d.DB.Query(`SELECT IFNULL(detail, '') FROM journal WHERE action = ? ORDER BY id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		l = append(l, s)
	}
	return l
}

// TestDossierSensibleExigeElevation: the file of a sensitive folder is
// only downloaded with an elevation token, and leaves a log line; an
// ordinary file is downloaded as before.
func TestDossierSensibleExigeElevation(t *testing.T) {
	d, mux, g := preparerGarde(t)
	_, f := configSensible(t, d)
	h, c := sessionWeb(t, d, mux, lea3)
	cible := "/library/files/" + id(f) + "/download"

	w := requete(h, httptest.NewRequest("GET", cible, nil), c)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "enable secret") {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if j := journalSensible(t, d, "library.audit.sensitive_download"); len(j) != 0 {
		t.Fatalf("journal sans téléchargement : %q", j)
	}
	// Token in the address: refused.
	if w := requete(h, httptest.NewRequest("GET", cible+"?elevation="+eleve(t, d, c), nil), c); w.Code != http.StatusForbidden {
		t.Fatalf("jeton dans l'adresse : %d", w.Code)
	}
	w = requete(h, postForm(cible, url.Values{"elevation": {eleve(t, d, c)}}), c)
	if w.Code != http.StatusOK || w.Body.String() != configEssai {
		t.Fatalf("avec élévation : %d %q", w.Code, w.Body.String())
	}
	if j := journalSensible(t, d, "library.audit.sensitive_download"); len(j) != 1 || !strings.Contains(j[0], "sw-acces-01_2026-12-05_0930.cfg") {
		t.Fatalf("journal : %q", j)
	}

	// An ordinary file of the site requires nothing more.
	if w := requete(h, httptest.NewRequest("GET", "/library/files/"+id(g.fichier1)+"/download", nil), c); w.Code != http.StatusOK || w.Body.String() != "nord" {
		t.Errorf("fichier ordinaire : %d", w.Code)
	}

	// The sheet shows the padlock and goes through an elevation form.
	page := requete(h, httptest.NewRequest("GET", "/library/files/"+id(f), nil), c).Body.String()
	for _, attendu := range []string{`data-sensible`, `action="` + cible + `" data-elevation`, `action="/library/files/` + id(f) + `/send"`} {
		if !strings.Contains(page, attendu) {
			t.Errorf("fiche sans %q :\n%s", attendu, page)
		}
	}
	_, envoi, _ := strings.Cut(page, `action="/library/files/`+id(f)+`/send"`)
	if tete, _, _ := strings.Cut(envoi, ">"); !strings.Contains(tete, "data-elevation") {
		t.Errorf("envoi sans élévation : %q", tete)
	}
	ordinaire := requete(h, httptest.NewRequest("GET", "/library/files/"+id(g.fichier1), nil), c).Body.String()
	if strings.Contains(ordinaire, "data-sensible") || strings.Contains(ordinaire, "data-elevation") {
		t.Error("fichier ordinaire marqué sensible")
	}
}

// TestEnvoyerSensibleEleve: "Envoyer vers…" a sensitive file requires
// elevation and leaves a log line.
func TestEnvoyerSensibleEleve(t *testing.T) {
	d, mux, _ := preparerGarde(t)
	_, f := configSensible(t, d)
	h, c := sessionWeb(t, d, mux, lea3)
	cible := "/library/files/" + id(f) + "/send"
	envoi := func(v url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", cible, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return requete(h, r, c)
	}
	if w := envoi(url.Values{"boitier": {"4"}, "duree": {"2"}}); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if e := d.Agents.(*apptest.FauxAgents).Envois(); len(e) != 0 {
		t.Fatalf("envoyé sans élévation : %+v", e)
	}
	if j := journalSensible(t, d, "library.audit.sensitive_sent"); len(j) != 0 {
		t.Fatalf("journal : %q", j)
	}
	if w := envoi(url.Values{"boitier": {"4"}, "duree": {"2"}, "elevation": {eleve(t, d, c)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("avec élévation : %d %s", w.Code, w.Body)
	}
	if e := d.Agents.(*apptest.FauxAgents).Envois(); len(e) != 1 {
		t.Fatalf("envois : %+v", e)
	}
	if j := journalSensible(t, d, "library.audit.sensitive_sent"); len(j) != 1 || !strings.Contains(j[0], "sw-acces-01_2026-12-05_0930.cfg") {
		t.Fatalf("journal : %q", j)
	}
}

// TestArbreSansSites: the library no longer shows any site folder,
// neither root, nor subfolder, nor link to a site without a tree.
func TestArbreSansSites(t *testing.T) {
	d, mux, g := preparerGarde(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0)`); err != nil {
		t.Fatal(err)
	}
	configSensible(t, d)
	for _, u := range []*app.Utilisateur{admin, lea3} {
		b := lire(mux, "/library", u).Body.String()
		if !strings.Contains(b, `href="/library?folder=`+id(g.cisco)+`"`) {
			t.Errorf("%s : dossier de la bibliothèque absent", u.Nom)
		}
		for _, absent := range []string{"Clinique Nord", "Cabinet Est", "Atelier Sud", "Rapports", "📁 Configurations",
			"folder=" + id(g.racine1) + `"`, "folder=" + id(g.racine2) + `"`, "/library?site="} {
			if strings.Contains(b, absent) {
				t.Errorf("%s : %q dans l'arbre", u.Nom, absent)
			}
		}
	}
}

// TestLibrarySiteRedirige: a site's old entry in the library leads to the
// site's Files tab, without creating anything.
func TestLibrarySiteRedirige(t *testing.T) {
	d, mux, _ := preparerGarde(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0)`); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*app.Utilisateur{admin, lea3} {
		w := lire(mux, "/library?site=3", u)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/sites/3/files" {
			t.Errorf("%s : %d %q", u.Nom, w.Code, w.Header().Get("Location"))
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id = 3`); n != 0 {
		t.Error("la redirection a créé l'arbre du site")
	}
	if w := lire(mux, "/library?site=x", admin); w.Code != http.StatusNotFound {
		t.Errorf("site illisible : %d", w.Code)
	}
}

// TestDepotTechnicienDuSite: Léa, technician of site 1, drops into the
// root and into the folders of site 1, including the sensitive folder
// (under elevation).
func TestDepotTechnicienDuSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	configs, _ := configSensible(t, d)
	h, c := sessionWeb(t, d, mux, lea3)
	for _, dos := range []int64{g.racine1, configs} {
		r := requeteEnvoi(t, dos, "releve.txt", []byte("relevé"))
		if dos == configs {
			r.Header.Set("X-Relais-Elevation", eleve(t, d, c))
		}
		if w := requete(h, r, c); w.Code != http.StatusSeeOther {
			t.Fatalf("dépôt dans %d : %d %s", dos, w.Code, w.Body)
		}
		if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ? AND nom = 'releve.txt' AND ajoute_par = 3`, dos); n != 1 {
			t.Errorf("dossier %d : %d fichiers déposés", dos, n)
		}
	}
	b := lire(mux, "/library?folder="+id(g.racine1), lea3).Body.String()
	if !strings.Contains(b, `action="/library/files"`) {
		t.Error("formulaire de dépôt absent pour la technicienne du site")
	}
}

// TestDepotTechnicienAutreSiteRefuse: Léa drops neither into a site that
// is not hers, nor into a library folder.
func TestDepotTechnicienAutreSiteRefuse(t *testing.T) {
	d, mux, g := preparerGarde(t)
	avant := compter(t, d, `SELECT COUNT(*) FROM fichiers`)
	for dos, code := range map[int64]int{g.rapports: http.StatusNotFound, g.racine2: http.StatusNotFound, g.cisco: http.StatusForbidden} {
		if w := servir(mux, requeteEnvoi(t, dos, "intrus.bin", []byte("x")), lea3); w.Code != code {
			t.Errorf("dépôt dans %d : %d, attendu %d", dos, w.Code, code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != avant {
		t.Errorf("%d fichiers, %d avant", n, avant)
	}
	if b := lire(mux, "/library?folder="+id(g.cisco), lea3).Body.String(); strings.Contains(b, `action="/library/files"`) {
		t.Error("formulaire de dépôt proposé dans la bibliothèque")
	}
}

// TestDeplacementSensible: sensitivity is not lost through a move. A file
// or a folder does not leave a sensitive folder for one that is not (nor
// for another site), even under elevation; every move or rename that
// touches a sensitive folder requires elevation; every move is logged.
func TestDeplacementSensible(t *testing.T) {
	d, mux, g := preparerGarde(t)
	dos, f := configSensible(t, d)
	sous := dossier(t, d, &dos, "Anciennes")
	divers := dossier(t, d, &g.racine1, "Divers")
	outils := dossier(t, d, nil, "Outils")
	h, c := sessionWeb(t, d, mux, admin)
	poste := func(chemin string, v url.Values) int {
		r := httptest.NewRequest("POST", chemin, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return requete(h, r, c).Code
	}
	avec := func(v url.Values) url.Values {
		v.Set("elevation", eleve(t, d, c))
		return v
	}
	dans := func(fichier, dossier int64) bool {
		return compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND dossier_id = ?`, fichier, dossier) == 1
	}
	sous_ := func(dossier, parent int64) bool {
		return compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id = ?`, dossier, parent) == 1
	}
	fiMove := "/library/files/" + id(f) + "/move"

	// Sensitive file: exit refused, with or without elevation, whatever the route.
	for _, cas := range []struct {
		nom     string
		chemin  string
		v       url.Values
		attendu int
	}{
		{"vers la bibliothèque, sans élévation", fiMove, url.Values{"dossier": {id(g.cisco)}}, http.StatusForbidden},
		{"vers la bibliothèque, élevé", fiMove, avec(url.Values{"dossier": {id(g.cisco)}}), http.StatusConflict},
		{"vers un dossier ordinaire du site, élevé", fiMove, avec(url.Values{"dossier": {id(divers)}}), http.StatusConflict},
		{"glissé vers la bibliothèque, sans élévation", "/library/move", url.Values{"fichier": {id(f)}, "vers": {id(outils)}}, http.StatusForbidden},
		{"glissé vers la bibliothèque, élevé", "/library/move", avec(url.Values{"fichier": {id(f)}, "vers": {id(outils)}}), http.StatusConflict},
		{"vers le sous-dossier sensible, sans élévation", fiMove, url.Values{"dossier": {id(sous)}}, http.StatusForbidden},
	} {
		if code := poste(cas.chemin, cas.v); code != cas.attendu || !dans(f, dos) {
			t.Errorf("%s : %d (attendu %d), toujours rangé : %v", cas.nom, code, cas.attendu, dans(f, dos))
		}
	}
	// To a sensitive folder of the same site, under elevation: allowed.
	if code := poste(fiMove, avec(url.Values{"dossier": {id(sous)}})); code != http.StatusSeeOther || !dans(f, sous) {
		t.Fatalf("vers le sous-dossier sensible, élevé : %d", code)
	}
	// An ordinary file entering a sensitive folder: elevation.
	if code := poste("/library/files/"+id(g.fichier1)+"/move", url.Values{"dossier": {id(dos)}}); code != http.StatusForbidden || !dans(g.fichier1, g.racine1) {
		t.Errorf("entrée sans élévation : %d", code)
	}
	// Between ordinary folders: without elevation, logged.
	if code := poste("/library/files/"+id(g.fichier1)+"/move", url.Values{"dossier": {id(divers)}}); code != http.StatusSeeOther || !dans(g.fichier1, divers) {
		t.Errorf("entre dossiers ordinaires : %d", code)
	}
	if j := journalSensible(t, d, "library.audit.file_moved"); len(j) != 2 ||
		!strings.Contains(j[0], "sw-acces-01_2026-12-05_0930.cfg") || !strings.Contains(j[1], "nord.md") {
		t.Errorf("journal des déplacements de fichiers : %q", j)
	}

	// Folder under a sensitive folder: it does not move up out of it.
	for _, cas := range []struct {
		nom     string
		chemin  string
		v       url.Values
		attendu int
	}{
		{"sans élévation", "/library/folders/" + id(sous) + "/move", url.Values{"parent": {id(g.racine1)}}, http.StatusForbidden},
		{"élevé", "/library/folders/" + id(sous) + "/move", avec(url.Values{"parent": {id(g.racine1)}}), http.StatusConflict},
		{"glissé, élevé", "/library/move", avec(url.Values{"dossier": {id(sous)}, "vers": {id(divers)}}), http.StatusConflict},
	} {
		if code := poste(cas.chemin, cas.v); code != cas.attendu || !sous_(sous, dos) {
			t.Errorf("dossier %s : %d (attendu %d)", cas.nom, code, cas.attendu)
		}
	}
	if s, err := Sensible(context.Background(), d, f); err != nil || !s {
		t.Fatalf("fichier plus sensible : %v %v", s, err)
	}
	// An ordinary folder entering a sensitive folder: elevation; its content
	// becomes sensitive and no longer comes out.
	if code := poste("/library/folders/"+id(divers)+"/move", url.Values{"parent": {id(dos)}}); code != http.StatusForbidden || !sous_(divers, g.racine1) {
		t.Errorf("dossier ordinaire vers un sensible, sans élévation : %d", code)
	}
	if code := poste("/library/folders/"+id(divers)+"/move", avec(url.Values{"parent": {id(dos)}})); code != http.StatusSeeOther || !sous_(divers, dos) {
		t.Fatalf("dossier ordinaire vers un sensible, élevé : %d", code)
	}
	if code := poste("/library/folders/"+id(divers)+"/move", avec(url.Values{"parent": {id(g.racine1)}})); code != http.StatusConflict || !sous_(divers, dos) {
		t.Errorf("le dossier ressort du dossier sensible : %d", code)
	}
	// The sensitive folder itself moves within its site, under elevation, and
	// stays sensitive.
	ailleurs := dossier(t, d, &g.racine1, "Archives")
	if code := poste("/library/folders/"+id(dos)+"/move", url.Values{"parent": {id(ailleurs)}}); code != http.StatusForbidden {
		t.Errorf("dossier sensible déplacé sans élévation : %d", code)
	}
	if code := poste("/library/folders/"+id(dos)+"/move", avec(url.Values{"parent": {id(ailleurs)}})); code != http.StatusSeeOther {
		t.Fatalf("dossier sensible déplacé, élevé : %d", code)
	}
	if s, err := Sensible(context.Background(), d, f); err != nil || !s {
		t.Fatalf("fichier plus sensible après le déplacement du dossier : %v %v", s, err)
	}
	// Renaming a sensitive folder: elevation.
	if code := poste("/library/folders/"+id(sous)+"/rename", url.Values{"nom": {"Vieilles"}}); code != http.StatusForbidden {
		t.Errorf("renommage sans élévation : %d", code)
	}
	if code := poste("/library/folders/"+id(sous)+"/rename", avec(url.Values{"nom": {"Vieilles"}})); code != http.StatusSeeOther {
		t.Errorf("renommage élevé : %d", code)
	}
	// An ordinary folder moves without elevation.
	if code := poste("/library/folders/"+id(outils)+"/move", url.Values{"parent": {id(g.cisco)}}); code != http.StatusSeeOther {
		t.Errorf("dossier ordinaire : %d", code)
	}
}

// TestConfigurationsSansSiteAdmin: the configurations of boxes without a
// site (Résultats › Configurations) are reserved for admins: a
// technician, even of all sites, sees them neither in the tree nor by
// direct address (404); the admin downloads them under elevation, with a
// log line.
func TestConfigurationsSansSiteAdmin(t *testing.T) {
	d, mux, _ := preparerGarde(t)
	ctx := context.Background()
	conf, err := DossierResultatsSensible(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	sous := dossier(t, d, &conf, "2025")
	f, err := AjouterFichier(ctx, d, sous, "sw-orphelin_2026-12-05_0100.cfg", strings.NewReader(configEssai), 0)
	if err != nil {
		t.Fatal(err)
	}
	resultats, err := DossierResultats(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	tous := &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	for _, u := range []*app.Utilisateur{lea3, tous} {
		for _, chemin := range []string{"/library?folder=" + id(conf), "/library?folder=" + id(sous), "/library/files/" + id(f), "/library/files/" + id(f) + "/download"} {
			if w := lire(mux, chemin, u); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "sw-orphelin") {
				t.Errorf("%s (tous sites : %v) : GET %s : %d", u.Nom, u.TousSites, chemin, w.Code)
			}
		}
		w := lire(mux, "/library?folder="+id(resultats), u)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "folder="+id(conf)+`"`) || strings.Contains(w.Body.String(), "sw-orphelin") {
			t.Errorf("%s : le dossier des résultats montre les configurations sans site : %d", u.Nom, w.Code)
		}
		if err := FichierVisible(ctx, d, u, f); err == nil {
			t.Errorf("%s : fichier visible", u.Nom)
		}
	}
	if w := lire(mux, "/library?folder="+id(resultats), admin); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "folder="+id(conf)) {
		t.Errorf("admin : dossier absent des résultats : %d", w.Code)
	}
	if w := lire(mux, "/library/files/"+id(f), admin); w.Code != http.StatusOK {
		t.Errorf("admin : page du fichier : %d", w.Code)
	}
	h, c := sessionWeb(t, d, mux, admin)
	dl := "/library/files/" + id(f) + "/download"
	if w := requete(h, httptest.NewRequest("GET", dl, nil), c); w.Code != http.StatusForbidden {
		t.Errorf("admin sans élévation : %d", w.Code)
	}
	if w := requete(h, postForm(dl, url.Values{"elevation": {eleve(t, d, c)}}), c); w.Code != http.StatusOK || w.Body.String() != configEssai {
		t.Errorf("admin élevé : %d", w.Code)
	}
	if j := journalSensible(t, d, "library.audit.sensitive_download"); len(j) != 1 || !strings.Contains(j[0], "sw-orphelin") {
		t.Errorf("journal : %q", j)
	}
}

// TestDepotEtSuppressionSensibles: dropping a file into a sensitive
// folder and deleting an empty sensitive folder require elevation and are
// logged.
func TestDepotEtSuppressionSensibles(t *testing.T) {
	d, mux, _ := preparerGarde(t)
	dos, _ := configSensible(t, d)
	vide := dossier(t, d, &dos, "Anciennes")
	h, c := sessionWeb(t, d, mux, admin)
	compte := func() int { return compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ?`, dos) }

	// Drop without elevation: refused, nothing is filed.
	r := requeteEnvoi(t, dos, "rt-01.cfg", []byte("hostname rt-01\n"))
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	if w := requete(h, r, c); w.Code != http.StatusForbidden || compte() != 1 {
		t.Fatalf("dépôt sans élévation : %d, %d fichier(s)", w.Code, compte())
	}
	// With the token in a header: filed and logged.
	r = requeteEnvoi(t, dos, "rt-01.cfg", []byte("hostname rt-01\n"))
	r.Header.Set("X-Relais-Elevation", eleve(t, d, c))
	if w := requete(h, r, c); w.Code != http.StatusSeeOther || compte() != 2 {
		t.Fatalf("dépôt élevé : %d, %d fichier(s)", w.Code, compte())
	}
	// Token in the address: refused; as the form's first field: accepted.
	r = requeteEnvoi(t, dos, "rt-02.cfg", []byte("hostname rt-02\n"))
	r.URL.RawQuery = "elevation=" + eleve(t, d, c)
	if w := requete(h, r, c); w.Code != http.StatusForbidden || compte() != 2 {
		t.Fatalf("jeton dans l'adresse : %d, %d fichier(s)", w.Code, compte())
	}
	var corps bytes.Buffer
	mw := multipart.NewWriter(&corps)
	mw.WriteField("elevation", eleve(t, d, c))
	mw.WriteField("dossier", id(dos))
	fw, _ := mw.CreateFormFile("fichier", "rt-03.cfg")
	fw.Write([]byte("hostname rt-03\n"))
	mw.Close()
	r = httptest.NewRequest("POST", "/library/files", &corps)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if w := requete(h, r, c); w.Code != http.StatusSeeOther || compte() != 3 {
		t.Fatalf("jeton en champ : %d, %d fichier(s)", w.Code, compte())
	}
	if j := journalSensible(t, d, "library.audit.sensitive_added"); len(j) != 2 || !strings.Contains(j[0], "rt-01.cfg") {
		t.Errorf("journal du dépôt : %q", j)
	}

	// Deletion of an empty sensitive folder (under Configurations).
	poste := func(v url.Values) int {
		r := httptest.NewRequest("POST", "/library/folders/"+id(vide)+"/delete", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return requete(h, r, c).Code
	}
	existe := func() bool { return compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ?`, vide) == 1 }
	if code := poste(url.Values{}); code != http.StatusForbidden || !existe() {
		t.Fatalf("suppression sans élévation : %d", code)
	}
	if code := poste(url.Values{"elevation": {eleve(t, d, c)}}); code != http.StatusSeeOther || existe() {
		t.Fatalf("suppression élevée : %d", code)
	}
	if j := journalSensible(t, d, "library.audit.folder_deleted"); len(j) != 1 || !strings.Contains(j[0], "Anciennes") {
		t.Errorf("journal de la suppression : %q", j)
	}
}

// postForm returns a form POST to chemin.
func postForm(chemin string, v url.Values) *http.Request {
	r := httptest.NewRequest("POST", chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// TestChangementDArbre: an ordinary file does not go from a site to the
// library (or to another site), nor the reverse, without elevation; the
// elevated move is logged.
func TestChangementDArbre(t *testing.T) {
	d, mux, g := preparerGarde(t)
	h, c := sessionWeb(t, d, mux, admin)
	poste := func(chemin string, v url.Values) int { return requete(h, postForm(chemin, v), c).Code }
	dans := func(f, dos int64) bool {
		return compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND dossier_id = ?`, f, dos) == 1
	}
	fi := "/library/files/" + id(g.fichier1) + "/move"
	for _, cas := range []struct {
		nom    string
		chemin string
		v      url.Values
	}{
		{"site → bibliothèque", fi, url.Values{"dossier": {id(g.cisco)}}},
		{"site → autre site", fi, url.Values{"dossier": {id(g.racine2)}}},
		{"glissé site → bibliothèque", "/library/move", url.Values{"fichier": {id(g.fichier1)}, "vers": {id(g.cisco)}}},
	} {
		if code := poste(cas.chemin, cas.v); code != http.StatusForbidden || !dans(g.fichier1, g.racine1) {
			t.Errorf("%s sans élévation : %d", cas.nom, code)
		}
	}
	if code := poste(fi, url.Values{"dossier": {id(g.cisco)}, "elevation": {eleve(t, d, c)}}); code != http.StatusSeeOther || !dans(g.fichier1, g.cisco) {
		t.Fatalf("site → bibliothèque, élevé : %d", code)
	}
	if code := poste(fi, url.Values{"dossier": {id(g.racine1)}}); code != http.StatusForbidden || !dans(g.fichier1, g.cisco) {
		t.Errorf("bibliothèque → site sans élévation : %d", code)
	}
	if j := journalSensible(t, d, "library.audit.file_moved"); len(j) != 1 || !strings.Contains(j[0], "nord.md") {
		t.Errorf("journal : %q", j)
	}
}
