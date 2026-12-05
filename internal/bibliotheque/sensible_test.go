package bibliotheque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Dossiers sensibles (Configurations d'un site) : leurs fichiers ne se
// téléchargent ni ne s'envoient sans élévation, et chaque accès est
// journalisé. La bibliothèque ne montre plus l'arbre des sites ; un
// technicien du site dépose dans les dossiers de son site.

// configEssai est le contenu d'une configuration sauvegardée de test.
const configEssai = "hostname sw-acces-01\nenable secret 5 $1$abcd$Essai\n"

// sessionWeb ouvre une session web complète de u, ouverte par TOTP (une
// action sensible exige alors un jeton d'élévation), et rend le routeur
// derrière le middleware d'authentification avec le cookie.
func sessionWeb(t *testing.T, d *app.Deps, mux http.Handler, u *app.Utilisateur) (http.Handler, *http.Cookie) {
	t.Helper()
	jeton := "session-" + u.Nom + "-" + id(u.ID)
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), u.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return auth.Middleware(d, mux), &http.Cookie{Name: "relais_session", Value: jeton}
}

// eleve rend un jeton d'élévation valide pour la session du cookie.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := "elevation-" + c.Value
	if _, err := d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

// requete sert r par h, avec le cookie de session.
func requete(h http.Handler, r *http.Request, c *http.Cookie) *httptest.ResponseRecorder {
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// configSensible range une configuration dans le dossier Configurations
// du site 1 et rend le dossier et le fichier.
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
	// Un site sans arbre : sa racine est créée avec le dossier.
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
	// Un dossier du même nom créé à la main devient sensible, sans doublon.
	manuel := dossier(t, d, &g.racine2, "Configurations")
	if x, err := DossierSensibleDuSite(ctx, d, 2, "Configurations"); err != nil || x != manuel {
		t.Fatalf("dossier existant : %d %v (attendu %d)", x, err, manuel)
	}
	if n := compter(t, d, `SELECT sensible FROM dossiers WHERE id = ?`, manuel); n != 1 {
		t.Error("dossier existant non marqué sensible")
	}

	// Configurations sans site : sous le dossier des résultats, sensible.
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

// journalSensible rend les détails des lignes de journal de l'action.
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

// TestDossierSensibleExigeElevation : le fichier d'un dossier sensible ne
// se télécharge qu'avec un jeton d'élévation, et laisse une ligne de
// journal ; un fichier ordinaire se télécharge comme avant.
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
	w = requete(h, httptest.NewRequest("GET", cible+"?elevation="+eleve(t, d, c), nil), c)
	if w.Code != http.StatusOK || w.Body.String() != configEssai {
		t.Fatalf("avec élévation : %d %q", w.Code, w.Body.String())
	}
	if j := journalSensible(t, d, "library.audit.sensitive_download"); len(j) != 1 || !strings.Contains(j[0], "sw-acces-01_2026-12-05_0930.cfg") {
		t.Fatalf("journal : %q", j)
	}

	// Un fichier ordinaire du site n'exige rien de plus.
	if w := requete(h, httptest.NewRequest("GET", "/library/files/"+id(g.fichier1)+"/download", nil), c); w.Code != http.StatusOK || w.Body.String() != "nord" {
		t.Errorf("fichier ordinaire : %d", w.Code)
	}

	// La fiche montre le cadenas et passe par un formulaire d'élévation.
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

// TestEnvoyerSensibleEleve : « Envoyer vers… » un fichier sensible exige
// l'élévation et laisse une ligne de journal.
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

// TestArbreSansSites : la bibliothèque ne montre plus aucun dossier de
// site, ni racine, ni sous-dossier, ni lien vers un site sans arbre.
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

// TestLibrarySiteRedirige : l'ancienne entrée d'un site dans la
// bibliothèque mène à l'onglet Fichiers du site, sans rien créer.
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

// TestDepotTechnicienDuSite : Léa, technicienne du site 1, dépose dans
// la racine et dans les dossiers du site 1, y compris le dossier sensible.
func TestDepotTechnicienDuSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	configs, _ := configSensible(t, d)
	for _, dos := range []int64{g.racine1, configs} {
		if w := servir(mux, requeteEnvoi(t, dos, "releve.txt", []byte("relevé")), lea3); w.Code != http.StatusSeeOther {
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

// TestDepotTechnicienAutreSiteRefuse : Léa ne dépose ni dans un site qui
// n'est pas le sien, ni dans un dossier de la bibliothèque.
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
