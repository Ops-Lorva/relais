package boitiers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// historiqueDeTest remplit Relais-04 : une session console, une session
// shell, une exécution de script, une sauvegarde rangée dans le site, une
// opération préparée et un ping, de 1000 à 1500 ; une exécution de
// Relais-02 (Cabinet Est).
func historiqueDeTest(t *testing.T, d *app.Deps) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO scripts (id, slug, nom, version, public, manifeste, etat) VALUES (10, 'diagnostic', 'Diagnostic du lien', '1', 'client', '', 'signe'),
			(11, 'sauvegarde', 'Sauvegarde', '1', 'technicien', '', 'signe')`,
		`INSERT INTO sessions_terminal (id, boitier_id, port_id, type, ouverte_par, debut, fin) VALUES (1, 4, 'console1', 'console', 2, 1000, 1600),
			(2, 4, NULL, 'shell', 1, 1100, 1160)`,
		`INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, lance_par, origine, connexion, etat, debut) VALUES
			('ex-s', 4, 1, 10, 'diagnostic', '1', 2, 'hub', NULL, 'echec', 1200),
			('ex-c', 4, 1, 11, 'sauvegarde', '1', 2, 'hub', 'console:console1', 'ok', 1300),
			('ex-autre', 2, 2, 10, 'diagnostic', '1', 2, 'hub', NULL, 'ok', 1250)`,
		`INSERT INTO dossiers (id, nom, site_id, sensible) VALUES (40, 'Configurations', 1, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom) VALUES (41, 40, 'SW-CLINIQUE_2026-12-05_0212.cfg')`,
		`INSERT INTO depots (execution_id, boitier_id, nom, type, fichier_id) VALUES ('ex-c', 4, 'running.cfg', 'running', 41)`,
		`INSERT INTO operations (id, boitier_id, site_id, connexion, script_id, titre, preparee_par, preparee_le, jusqua) VALUES (5, 4, 1, 'console:console1', 10, 'Diagnostic à faire', 2, 1400, 9999999999)`,
		`INSERT INTO outils_executions (id, boitier_id, type, params, lance_par, lance_le, fini_le) VALUES ('o-1', 4, 'ping', '{"cible":"192.0.2.1","nombre":"4"}', 1, 1500, 1504)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// lignes rend les data-href des lignes du tableau, dans l'ordre.
func lignes(html string) []string {
	var l []string
	for _, p := range strings.Split(html, `<tr data-href="`)[1:] {
		l = append(l, p[:strings.IndexByte(p, '"')])
	}
	return l
}

// TestHistoriqueUnion : sessions, exécutions, configurations sauvegardées,
// opérations et outils du boîtier, du plus récent au plus ancien ; rien
// d'un autre boîtier.
func TestHistoriqueUnion(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	w := faire(t, mux, lea, "GET", "/devices/4/history", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	html := w.Body.String()
	attendu := []string{"/devices/4/tools/runs/o-1", "/operations/5", "/executions/ex-c", "/executions/ex-s", "/sessions/2", "/sessions/1"}
	if got := lignes(html); strings.Join(got, " ") != strings.Join(attendu, " ") {
		t.Fatalf("lignes %v, attendu %v", got, attendu)
	}
	for _, m := range []string{`aria-current="page">Historique`, `class="tape">Relais-04`,
		"SW-CLINIQUE_2026-12-05_0212.cfg", `href="/sites/1/files?f=41"`, "Configuration sauvegardée",
		"Diagnostic du lien", "Diagnostic à faire", "192.0.2.1", "SW-CLINIQUE", "Shell du boîtier", "Léa", "Bruno"} {
		if !strings.Contains(html, m) {
			t.Errorf("manque %q", m)
		}
	}
	if strings.Contains(html, "ex-autre") {
		t.Error("exécution d'un autre boîtier")
	}
}

// TestHistoriqueSessionDeScript : une session ouverte par un script
// porte le nom du script, pas l'identifiant de son exécution.
func TestHistoriqueSessionDeScript(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	if _, err := d.DB.Exec(`INSERT INTO sessions_terminal (id, boitier_id, port_id, type, debut, fin, technicien) VALUES (3, 4, 'console1', 'console', 1310, 1320, 'script:ex-c')`); err != nil {
		t.Fatal(err)
	}
	html := faire(t, mux, lea, "GET", "/devices/4/history?k=session", nil).Body.String()
	i := strings.Index(html, `<tr data-href="/sessions/3"`)
	if i < 0 {
		t.Fatal("session absente")
	}
	ligne := html[i : i+strings.Index(html[i:], "</tr>")]
	if !strings.Contains(ligne, "<td>Sauvegarde</td>") || strings.Contains(ligne, "ex-c") {
		t.Fatalf("ligne %s", ligne)
	}
}

// TestHistoriqueSessionSSH : une session du terminal SSH porte le nom de
// l'adresse déclarée (nom lu), pas une console.
func TestHistoriqueSessionSSH(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	for _, q := range []string{
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, ajoutee_le) VALUES (4, 'ssh', '192.0.2.10', 22, 'rtr-wan-01', 1)`,
		`INSERT INTO sessions_terminal (id, boitier_id, port_id, type, ouverte_par, debut, fin) VALUES (3, 4, 'ssh:192.0.2.10', 'ssh', 2, 1310, 1320)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	html := faire(t, mux, lea, "GET", "/devices/4/history?k=session", nil).Body.String()
	i := strings.Index(html, `<tr data-href="/sessions/3"`)
	if i < 0 {
		t.Fatal("session absente")
	}
	ligne := html[i : i+strings.Index(html[i:], "</tr>")]
	if !strings.Contains(ligne, "rtr-wan-01") || strings.Contains(ligne, "console:") {
		t.Fatalf("ligne %s", ligne)
	}
}

// TestHistoriqueFiltre : ?k= ne garde qu'un genre ; une valeur inconnue
// montre tout, sans ressortir.
func TestHistoriqueFiltre(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	for k, attendu := range map[string]string{
		"session": "/sessions/2 /sessions/1",
		"script":  "/operations/5 /executions/ex-s",
		"config":  "/executions/ex-c",
		"outil":   "/devices/4/tools/runs/o-1",
	} {
		html := faire(t, mux, lea, "GET", "/devices/4/history?k="+k, nil).Body.String()
		if got := strings.Join(lignes(html), " "); got != attendu {
			t.Errorf("k=%s : %s", k, got)
		}
		if !strings.Contains(html, `href="/devices/4/history?k=`+k+`" aria-pressed="true"`) {
			t.Errorf("k=%s : puce non choisie", k)
		}
	}
	html := faire(t, mux, lea, "GET", "/devices/4/history?k=%22%3E%3Cimg%20src%3Dx%3E", nil).Body.String()
	if len(lignes(html)) != 6 || strings.Contains(html, "img src") || !strings.Contains(html, `href="/devices/4/history" aria-pressed="true"`) {
		t.Error("k inconnu")
	}
}

// TestHistoriquePagination : 50 lignes par page, pages suivante et
// précédente, filtre gardé ; une page illisible est la première.
func TestHistoriquePagination(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	for i := range 120 {
		if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le) VALUES (?, 4, 'ping', '{"cible":"192.0.2.9"}', ?)`,
			fmt.Sprintf("p-%03d", i), 2000+i); err != nil {
			t.Fatal(err)
		}
	}
	for chemin, n := range map[string]int{"/devices/4/history": 50, "/devices/4/history?p=2": 50, "/devices/4/history?p=3": 26,
		"/devices/4/history?p=0": 50, "/devices/4/history?p=abc": 50, "/devices/4/history?p=99": 0, "/devices/4/history?k=outil&p=3": 21} {
		if got := len(lignes(faire(t, mux, lea, "GET", chemin, nil).Body.String())); got != n {
			t.Errorf("%s : %d lignes, %d attendues", chemin, got, n)
		}
	}
	html := faire(t, mux, lea, "GET", "/devices/4/history?k=outil&p=2", nil).Body.String()
	for _, m := range []string{`href="/devices/4/history?k=outil&amp;p=3"`, `href="/devices/4/history?k=outil"`} {
		if !strings.Contains(html, m) {
			t.Errorf("manque %q", m)
		}
	}
	if html := faire(t, mux, lea, "GET", "/devices/4/history?k=outil&p=3", nil).Body.String(); strings.Contains(html, "p=4") {
		t.Error("page suivante après la dernière")
	}
}

// TestHistoriqueAutreSite404 : boîtier d'un autre site, inconnu ou
// illisible : 404.
func TestHistoriqueAutreSite404(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	for _, chemin := range []string{"/devices/2/history", "/devices/99/history", "/devices/x/history"} {
		if w := faire(t, mux, marcNord, "GET", chemin, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "ex-autre") {
			t.Errorf("%s : %d", chemin, w.Code)
		}
	}
}

// TestHistoriqueRapide : 10 000 lignes par table, la première page et la
// vingtième se lisent en moins de 50 ms (le coût d'une page croît avec son
// rang : décalage, pas de curseur).
func TestHistoriqueRapide(t *testing.T) {
	if testing.Short() || sousRace {
		t.Skip("banc")
	}
	d, _ := parc(t)
	historiqueDeTest(t, d)
	tx, err := d.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10000 {
		for _, q := range []string{
			`INSERT INTO sessions_terminal (boitier_id, port_id, type, ouverte_par, debut, fin) VALUES (4, 'console1', 'console', 2, ?, NULL)`,
			`INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, lance_par, origine, etat, debut) VALUES ('b-' || ?, 4, 1, 10, 'diagnostic', '1', 2, 'hub', 'ok', ?)`,
			`INSERT INTO operations (boitier_id, site_id, script_id, preparee_par, preparee_le, jusqua) VALUES (4, 1, 10, 2, ?, 9999999999)`,
			`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le) VALUES ('q-' || ?, 4, 'ping', '{}', ?)`,
		} {
			args := []any{3000 + i}
			if strings.Count(q, "?") == 2 {
				args = []any{i, 3000 + i}
			}
			if _, err := tx.Exec(q, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, page := range []int{1, 20} {
		meilleur := time.Hour
		for range 3 {
			debut := time.Now()
			l, _, err := historique(context.Background(), d, 4, "", page)
			if err != nil || len(l) != parPage {
				t.Fatalf("page %d : %d lignes, %v", page, len(l), err)
			}
			meilleur = min(meilleur, time.Since(debut))
		}
		if meilleur > 50*time.Millisecond {
			t.Errorf("page %d : %v", page, meilleur)
		}
	}
}
