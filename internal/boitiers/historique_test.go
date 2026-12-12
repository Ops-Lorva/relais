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

// historiqueDeTest fills Relais-04: a console session, a shell session, a
// script execution, a backup filed in the site, a prepared operation and a
// ping, from 1000 to 1500; an execution of Relais-02 (Cabinet Est).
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

// lignes returns the data-href of the table's rows, in order.
func lignes(html string) []string {
	var l []string
	for _, p := range strings.Split(html, `<tr data-href="`)[1:] {
		l = append(l, p[:strings.IndexByte(p, '"')])
	}
	return l
}

// TestHistoriqueUnion: the box's sessions, executions, saved
// configurations, operations and tools, from the most recent to the
// oldest; nothing from another box.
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

// TestHistoriqueSessionDeScript: a session opened by a script carries the
// script's name, not its execution's identifier.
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

// TestHistoriqueSessionSSH: an SSH terminal session carries the name of
// the declared address (read name), not a console.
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

// TestHistoriqueFiltre: ?k= keeps only one kind; an unknown value shows
// everything, without echoing it.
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

// TestHistoriquePagination: 50 rows per page, next and previous pages,
// filter kept; an unreadable page is the first.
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

// TestHistoriqueAutreSite404: box of another site, unknown or unreadable:
// 404.
func TestHistoriqueAutreSite404(t *testing.T) {
	d, mux := parc(t)
	historiqueDeTest(t, d)
	for _, chemin := range []string{"/devices/2/history", "/devices/99/history", "/devices/x/history"} {
		if w := faire(t, mux, marcNord, "GET", chemin, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "ex-autre") {
			t.Errorf("%s : %d", chemin, w.Code)
		}
	}
}

// TestHistoriqueIndexe: the sessions, executions and tools branches walk
// their (boitier_id, time) index, already in order, instead of scanning
// or sorting their table, whatever the page. (The operations branch is
// sorted: its index is on jusqua.)
func TestHistoriqueIndexe(t *testing.T) {
	d, _ := parc(t)
	for _, page := range []int{1, 20} {
		q, args := requeteHistorique(4, "", page)
		rows, err := d.DB.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		type etape struct {
			parent int
			detail string
		}
		plan := map[int]etape{}
		for rows.Next() {
			var id, parent, inutilise int
			var detail string
			if err := rows.Scan(&id, &parent, &inutilise, &detail); err != nil {
				t.Fatal(err)
			}
			plan[id] = etape{parent, detail}
		}
		rows.Close()
		for _, index := range []string{"sessions_terminal_boitier", "executions_boitier", "outils_executions_boitier"} {
			branche := -1
			for _, e := range plan {
				if strings.HasPrefix(e.detail, "SEARCH ") && strings.Contains(e.detail, " USING INDEX "+index+" (boitier_id=?)") {
					branche = e.parent
				}
			}
			if branche < 0 {
				t.Errorf("page %d : %s not used", page, index)
				continue
			}
			for _, e := range plan {
				if e.parent == branche && strings.HasPrefix(e.detail, "USE TEMP B-TREE") {
					t.Errorf("page %d : the branch of %s sorts its rows", page, index)
				}
			}
		}
	}
}

// TestHistoriqueRapide: 10,000 rows per table; the first page and the
// twentieth cost a fraction of the deepest one, which reads every row of
// the box. The bound is relative, measured on the same machine at the
// same moment, so that a loaded runner slows both sides: a branch that
// sorts its whole table instead of walking its index brings a page close
// to the deepest one's cost.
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
	// meilleur returns the best of 5 readings of page.
	meilleur := func(page int) time.Duration {
		m := time.Hour
		for range 5 {
			debut := time.Now()
			l, _, err := historique(context.Background(), d, 4, "", page)
			if err != nil || len(l) != parPage {
				t.Fatalf("page %d : %d lignes, %v", page, len(l), err)
			}
			m = min(m, time.Since(debut))
		}
		return m
	}
	profonde := meilleur(40000 / parPage)
	for _, page := range []int{1, 20} {
		if m := meilleur(page); m*2 > profonde {
			t.Errorf("page %d : %v, deepest page %v", page, m, profonde)
		} else {
			t.Logf("page %d : %v, deepest page %v", page, m, profonde)
		}
	}
}
