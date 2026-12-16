package sessions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: toutesLesSessions(), Sites: []int64{1}}
)

const castOrigine = `{"version":2,"width":80,"height":24,"timestamp":1764600000,"title":"Relais-01 · Console 1"}
[0.100000,"m","main: Bruno"]
[0.200000,"o","SW-CLINIQUE#"]
[1.500000,"r","120x32"]
[2.000000,"o","show ver\r\n"]
`

// banc: sites 1 and 2; Relais-01 (site 1), Relais-02 (site 2), Relais-03
// (without a site); one closed and recorded session per box (ids 1 to 3).
func banc(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1), (2, 'Relais-02', 2), (3, 'Relais-03', NULL)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'Console 1')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'bruno@example.test', 'Bruno', 'admin', 'x', 0), (2, 'marc@example.test', 'Marc', 'technicien', 'x', 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for b := int64(1); b <= 3; b++ {
		enregistrer(t, d, b, 1764600000, true, []byte(castOrigine), true)
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux
}

// enregistrer creates a sessions_terminal row and its encrypted file containing
// clair; without clore, the writer is not closed (crashed hub) and fin stays NULL.
func enregistrer(t *testing.T, d *app.Deps, boitier, debut int64, finie bool, clair []byte, clore bool) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO sessions_terminal (boitier_id, port_id, type, ouverte_par, debut, octets, titre) VALUES (?, 'console1', 'console', 1, ?, 0, 't')`, boitier, debut)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	chemin := filepath.Join("sessions", fmt.Sprintf("%d.cast.rlv", id))
	complet := filepath.Join(d.Cfg.Donnees, chemin)
	if err := os.MkdirAll(filepath.Dir(complet), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(complet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := d.Cles.Ecrivain(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(clair); err != nil {
		t.Fatal(err)
	}
	if clore {
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	if _, err := d.DB.Exec(`UPDATE sessions_terminal SET chemin = ? WHERE id = ?`, filepath.ToSlash(chemin), id); err != nil {
		t.Fatal(err)
	}
	if finie {
		if _, err := d.DB.Exec(`UPDATE sessions_terminal SET fin = ?, octets = ? WHERE id = ?`, debut+1380, len(clair), id); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func get(mux *http.ServeMux, u *app.Utilisateur, url string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", url, nil), u), "fr"))
	return w
}

func TestListeFiltreeParSite(t *testing.T) {
	_, mux := banc(t)

	w := get(mux, bruno, "/sessions")
	if w.Code != http.StatusOK {
		t.Fatalf("admin : %d", w.Code)
	}
	for _, n := range []string{"Relais-01", "Relais-02", "Relais-03", `href="/sessions/2"`, "Console 1", "Bruno", "23 min"} {
		if !strings.Contains(w.Body.String(), n) {
			t.Errorf("admin : %q absent", n)
		}
	}

	w = get(mux, marc, "/sessions")
	corps := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("technicien : %d", w.Code)
	}
	if !strings.Contains(corps, `href="/sessions/1"`) || !strings.Contains(corps, `href="/sessions/3"`) {
		t.Error("technicien : sessions de son site ou sans site absentes")
	}
	if strings.Contains(corps, "Relais-02") || strings.Contains(corps, `href="/sessions/2"`) {
		t.Error("technicien : session d'un autre site visible")
	}

	w = get(mux, bruno, "/sessions?device=1")
	corps = w.Body.String()
	if !strings.Contains(corps, `href="/sessions/1"`) || strings.Contains(corps, `href="/sessions/3"`) {
		t.Error("filtre boîtier ignoré")
	}
	if !strings.Contains(corps, `<option value="1" selected>`) {
		t.Error("boîtier filtré non sélectionné")
	}

	// Filtering on an invisible box shows nothing.
	if corps := get(mux, marc, "/sessions?device=2").Body.String(); strings.Contains(corps, `href="/sessions/2"`) {
		t.Error("filtre sur un boîtier d'un autre site")
	}
}

func TestCastAutreSite(t *testing.T) {
	_, mux := banc(t)
	for _, url := range []string{"/sessions/2", "/sessions/2/cast", "/sessions/2/cast?download=1", "/sessions/99/cast", "/sessions/x/cast"} {
		w := get(mux, marc, url)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", url, w.Code)
		}
		if strings.Contains(w.Body.String(), "SW-CLINIQUE") || strings.Contains(w.Body.String(), "Relais-02") {
			t.Errorf("%s : fuite", url)
		}
	}
	if w := get(mux, marc, "/sessions/1/cast"); w.Code != http.StatusOK {
		t.Errorf("session de son site : %d", w.Code)
	}
}

func TestCastDechiffre(t *testing.T) {
	d, mux := banc(t)
	w := get(mux, bruno, "/sessions/1/cast")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/x-asciicast" {
		t.Errorf("Content-Type %q", ct)
	}
	if w.Header().Get("Content-Disposition") != "" {
		t.Error("pièce jointe sans download")
	}
	if w.Body.String() != castOrigine {
		t.Fatalf("cast :\n%s", w.Body.String())
	}
	premiere, _, _ := strings.Cut(w.Body.String(), "\n")
	var entete map[string]any
	if err := json.Unmarshal([]byte(premiere), &entete); err != nil || entete["version"] != 2.0 {
		t.Fatalf("en-tête %q : %v", premiere, err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'sessions.audit.downloaded'`).Scan(&n)
	if n != 0 {
		t.Fatal("lecture journalisée comme un téléchargement")
	}
}

func TestCastTelecharger(t *testing.T) {
	d, mux := banc(t)
	w := get(mux, marc, "/sessions/1/cast?download=1")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "session-1.cast") {
		t.Errorf("Content-Disposition %q", cd)
	}
	if w.Body.String() != castOrigine {
		t.Fatal("contenu téléchargé différent")
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'sessions.audit.downloaded' AND detail = '1' AND acteur = 'Marc' AND acteur_id = 2 AND boitier_id = 1`).Scan(&n)
	if n != 1 {
		t.Fatalf("journal : %d lignes", n)
	}
}

func TestSessionEnCours(t *testing.T) {
	d, mux := banc(t)
	id := enregistrer(t, d, 1, 1764700000, false, []byte(castOrigine[:40]), false)

	corps := get(mux, bruno, "/sessions").Body.String()
	if !strings.Contains(corps, "en cours") {
		t.Error("badge en cours absent")
	}
	if strings.Contains(corps, fmt.Sprintf(`href="/sessions/%d"`, id)) {
		t.Error("lien de relecture vers une session en cours")
	}
	if w := get(mux, bruno, fmt.Sprintf("/sessions/%d/cast", id)); w.Code != http.StatusConflict {
		t.Fatalf("cast d'une session en cours : %d", w.Code)
	}
	w := get(mux, bruno, fmt.Sprintf("/sessions/%d", id))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data-cast") {
		t.Fatalf("page d'une session en cours : %d, lecteur présent", w.Code)
	}
}

func TestPageRelecture(t *testing.T) {
	_, mux := banc(t)
	w := get(mux, bruno, "/sessions/1")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	corps := w.Body.String()
	for _, n := range []string{
		`<div class="crumb"><a href="/sessions?device=1">`, `<div class="ph">`, `href="/devices/1">Relais-01</a>`, "Bruno", "Console 1", `class="termbar"`,
		`data-cast="/sessions/1/cast"`, `class="timeline"`, `data-action="lire"`, `data-action="vitesse"`,
		`href="/sessions/1/cast?download=1"`,
		"/static/vendor/xterm/xterm.js", "/static/js/relecture.js", "/static/vendor/xterm/xterm.css",
	} {
		if !strings.Contains(corps, n) {
			t.Errorf("%q absent", n)
		}
	}
	if strings.Contains(corps, "incomplet") {
		t.Error("session complète marquée incomplète")
	}
}

// grosCast returns an asciicast of more than two encryption blocks.
func grosCast() []byte {
	var b strings.Builder
	b.WriteString(`{"version":2,"width":80,"height":24,"timestamp":1764600000,"title":"Relais-01 · Console 1"}` + "\n")
	for i := 0; b.Len() < 2*chiffrement.TailleBloc+5000; i++ {
		fmt.Fprintf(&b, "[%d.000000,\"o\",\"ligne %05d %s\\r\\n\"]\n", i, i, strings.Repeat("x", 60))
	}
	return []byte(b.String())
}

func TestMarquerInterrompues(t *testing.T) {
	d, _ := banc(t)
	ctx := context.Background()
	gros := grosCast()
	id := enregistrer(t, d, 1, 1764700000, false, gros, false)
	complet := filepath.Join(d.Cfg.Donnees, "sessions", fmt.Sprintf("%d.cast.rlv", id))
	avant, _ := os.Stat(complet)

	n, err := MarquerInterrompues(ctx, d)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	var fin, interrompue int64
	if err := d.DB.QueryRow(`SELECT fin, interrompue FROM sessions_terminal WHERE id = ?`, id).Scan(&fin, &interrompue); err != nil {
		t.Fatal(err)
	}
	if fin < 1764700000 || interrompue != 1 {
		t.Fatalf("fin=%d interrompue=%d", fin, interrompue)
	}
	// Normally closed sessions do not move.
	var autres int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE id <> ? AND (interrompue <> 0 OR fin <> debut + 1380)`, id).Scan(&autres)
	if autres != 0 {
		t.Fatal("session close modifiée")
	}
	apres, err := os.Stat(complet)
	if err != nil || apres.Size() != avant.Size() {
		t.Fatalf("fichier touché : %v", err)
	}
	if n, err := MarquerInterrompues(ctx, d); err != nil || n != 0 {
		t.Fatalf("second passage : n=%d err=%v", n, err)
	}
}

// lignesCast checks that each line of the cast is complete JSON and
// returns their number.
func lignesCast(t *testing.T, r io.Reader) int {
	t.Helper()
	s := bufio.NewScanner(r)
	s.Buffer(nil, 1<<20)
	n := 0
	for s.Scan() {
		if !json.Valid(s.Bytes()) {
			t.Fatalf("ligne %d illisible : %q", n+1, s.Text())
		}
		n++
	}
	return n
}

func TestCastInterrompu(t *testing.T) {
	gros := grosCast()
	total := strings.Count(string(gros), "\n")

	// Crashed hub: the writer was never closed, the file stops on a block
	// boundary; or else cut in the middle of a block.
	for _, cas := range []struct {
		nom     string
		blocs   int // complete blocks expected
		tronque func(chemin string)
	}{
		{"frontière de bloc", 2, func(string) {}},
		{"milieu de bloc", 1, func(chemin string) {
			fi, _ := os.Stat(chemin)
			os.Truncate(chemin, fi.Size()-1000)
		}},
	} {
		t.Run(cas.nom, func(t *testing.T) {
			d, mux := banc(t)
			id := enregistrer(t, d, 1, 1764700000, false, gros, false)
			cas.tronque(filepath.Join(d.Cfg.Donnees, "sessions", fmt.Sprintf("%d.cast.rlv", id)))
			if _, err := MarquerInterrompues(context.Background(), d); err != nil {
				t.Fatal(err)
			}

			w := get(mux, bruno, fmt.Sprintf("/sessions/%d/cast", id))
			if w.Code != http.StatusOK {
				t.Fatalf("%d", w.Code)
			}
			if !strings.HasPrefix(w.Body.String(), `{"version":2`) {
				t.Fatal("en-tête perdu")
			}
			n := lignesCast(t, w.Body)
			if n < 2 || n >= total {
				t.Fatalf("%d lignes lues sur %d", n, total)
			}
			lu := get(mux, bruno, fmt.Sprintf("/sessions/%d/cast", id)).Body.String()
			if !strings.HasPrefix(string(gros), lu) {
				t.Fatal("contenu lu différent du début de l'enregistrement")
			}
			// Everything readable is returned: up to the last complete block, give or
			// take the last whole line.
			if len(lu) <= (cas.blocs-1)*chiffrement.TailleBloc || len(lu) > cas.blocs*chiffrement.TailleBloc {
				t.Fatalf("%d octets lus, %d blocs attendus", len(lu), cas.blocs)
			}

			page := get(mux, bruno, fmt.Sprintf("/sessions/%d", id)).Body.String()
			if !strings.Contains(page, "Enregistrement incomplet") || !strings.Contains(page, "data-cast") {
				t.Error("page : mention incomplet ou lecteur absent")
			}
			if liste := get(mux, bruno, "/sessions").Body.String(); !strings.Contains(liste, "incomplet") ||
				!strings.Contains(liste, fmt.Sprintf(`href="/sessions/%d"`, id)) {
				t.Error("liste : badge incomplet ou lien absent")
			}
		})
	}
}

func TestCastInterrompuIllisible(t *testing.T) {
	// Crashed before the first block: nothing readable, no error.
	d, mux := banc(t)
	id := enregistrer(t, d, 1, 1764700000, false, []byte(castOrigine), false)
	if _, err := MarquerInterrompues(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	w := get(mux, bruno, fmt.Sprintf("/sessions/%d/cast", id))
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}

// TestSessionsParametresAnglais: the list is filtered by ?device= and
// paginated by ?before=; the old names are no longer read.
func TestSessionsParametresAnglais(t *testing.T) {
	d, mux := banc(t)
	corps := get(mux, bruno, "/sessions?device=1").Body.String()
	if !strings.Contains(corps, `href="/sessions/1"`) || strings.Contains(corps, `href="/sessions/3"`) {
		t.Error("?device= ignoré")
	}
	if !strings.Contains(corps, `name="device"`) {
		t.Error("formulaire sans champ device")
	}
	if strings.Contains(get(mux, bruno, "/sessions?boitier=1").Body.String(), `<option value="1" selected>`) {
		t.Error("?boitier= encore lu")
	}
	corps = get(mux, bruno, "/sessions?before=3").Body.String()
	if strings.Contains(corps, `href="/sessions/3"`) || !strings.Contains(corps, `href="/sessions/2"`) {
		t.Error("?before= ignoré")
	}
	for i := 0; i < lignesListe; i++ {
		enregistrer(t, d, 1, 1764700000, true, []byte(castOrigine), true)
	}
	if corps := get(mux, bruno, "/sessions").Body.String(); !strings.Contains(corps, "&amp;before=") {
		t.Error("lien de page suivante sans before")
	}
	if corps := get(mux, bruno, "/sessions/1").Body.String(); !strings.Contains(corps, `href="/sessions?device=1"`) ||
		!strings.Contains(corps, `href="/sessions/1/cast?download=1"`) {
		t.Error("relecture : liens sans device ou download")
	}
}

// TestCastDownload: ?download=1 returns an attachment, logged through a
// key; the old ?telecharger=1 no longer is one.
func TestCastDownload(t *testing.T) {
	d, mux := banc(t)
	w := get(mux, marc, "/sessions/1/cast?download=1")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "session-1.cast") {
		t.Errorf("Content-Disposition %q", cd)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'sessions.audit.downloaded' AND detail = '1' AND acteur_id = 2 AND boitier_id = 1`).Scan(&n)
	if n != 1 {
		t.Fatalf("journal : %d lignes", n)
	}
	if w := get(mux, marc, "/sessions/1/cast?telecharger=1"); w.Header().Get("Content-Disposition") != "" {
		t.Error("?telecharger=1 encore lu")
	}
}

func TestSessionLocaleDansLaListe(t *testing.T) {
	d, mux := banc(t)
	jeton := jetonBoitier(t, d)
	if w := deposer(d, requeteDepot(t, jeton, metaMarc, []byte(castLocal))); w.Code != http.StatusCreated {
		t.Fatalf("dépôt : %d", w.Code)
	}
	for _, u := range []*app.Utilisateur{bruno, marc} {
		corps := get(mux, u, "/sessions").Body.String()
		if !strings.Contains(corps, `<span class="badge">boîtier</span>`) || !strings.Contains(corps, "Marc") {
			t.Errorf("%s : badge ou technicien absent", u.Nom)
		}
		if n := strings.Count(corps, "boîtier</span>"); n != 1 {
			t.Errorf("%s : %d badges, 1 attendu", u.Nom, n)
		}
	}
}

// TestSessionShell: a shell session (without a port) is named "Shell" in
// the list and the replay, in the user's language.
func TestSessionShell(t *testing.T) {
	d, mux := banc(t)
	id := enregistrer(t, d, 1, 1764600100, true, []byte(castOrigine), true)
	if _, err := d.DB.Exec(`UPDATE sessions_terminal SET type = 'shell', port_id = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ langue, attendu string }{{"fr", "Shell"}, {"en", "Shell"}, {"es", "Shell"}} {
		for _, u := range []string{"/sessions", fmt.Sprintf("/sessions/%d", id)} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", u, nil), bruno), c.langue))
			if w.Code != http.StatusOK {
				t.Fatalf("%s %s : %d", c.langue, u, w.Code)
			}
			corps := w.Body.String()
			if !strings.Contains(corps, ">"+c.attendu+"<") {
				t.Errorf("%s %s : « %s » absent", c.langue, u, c.attendu)
			}
			if strings.Contains(corps, "sessions.port.shell") {
				t.Errorf("%s %s : clé non traduite", c.langue, u)
			}
		}
	}
}

// TestActiviteOnglets: Sessions is the Activité tab; the Journal only
// appears there for an admin; filters by box and by person.
func TestActiviteOnglets(t *testing.T) {
	d, mux := banc(t)
	enregistrer(t, d, 1, 100, true, []byte("x"), true)
	page := func(u *app.Utilisateur, q string) string {
		r := httptest.NewRequest("GET", "/sessions"+q, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
		return w.Body.String()
	}
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	tech := &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: toutesLesSessions(), TousSites: true}
	b := page(admin, "")
	for _, m := range []string{"<h1>Activité</h1>", `<nav class="tabs"`, `class="on" href="/sessions"`, `href="/audit"`, `class="filters"`, `name="device"`, `name="user"`} {
		if !strings.Contains(b, m) {
			t.Errorf("sessions sans %q", m)
		}
	}
	if strings.Contains(page(tech, ""), `href="/audit"`) {
		t.Error("onglet Journal pour un technicien")
	}
	if strings.Contains(page(admin, "?user=999"), `href="/sessions/`) {
		t.Error("filtre par personne sans effet")
	}
}

// TestNomDeLaConnexion: the list and the replay name the connection like
// the Terminal tab: chosen name, otherwise read, otherwise "Console N" or
// the address; never "ssh:<adresse>" nor the USB adapter's name.
func TestNomDeLaConnexion(t *testing.T) {
	d, mux := banc(t)
	for _, q := range []string{
		`INSERT INTO ports_console (boitier_id, port_id, nom, nom_lu, nom_choisi) VALUES
			(1, 'console2', 'FT232R USB UART', 'SW-CORE', NULL), (1, 'console3', 'FT232R USB UART', 'SW-LU', 'Baie A'),
			(1, 'console4', 'FT232R USB UART', NULL, NULL)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, nom_choisi) VALUES
			(1, 'ssh', '192.0.2.10', 22, 'rtr-wan-01', NULL), (1, 'ssh', '192.0.2.11', 22, NULL, NULL)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	attendus := map[string]string{"console2": "SW-CORE", "console3": "Baie A", "console4": "Console 4",
		"ssh:192.0.2.10": "rtr-wan-01", "ssh:192.0.2.11": "192.0.2.11"}
	ids := map[string]int64{}
	for port := range attendus {
		id := enregistrer(t, d, 1, 1764600000, true, []byte(castOrigine), true)
		typ := "console"
		if strings.HasPrefix(port, "ssh:") {
			typ = "ssh"
		}
		if _, err := d.DB.Exec(`UPDATE sessions_terminal SET port_id = ?, type = ? WHERE id = ?`, port, typ, id); err != nil {
			t.Fatal(err)
		}
		ids[port] = id
	}
	liste := get(mux, bruno, "/sessions?device=1").Body.String()
	for port, nom := range attendus {
		if !strings.Contains(liste, "<td>"+nom+"</td>") {
			t.Errorf("liste : %s sans %q", port, nom)
		}
		r := get(mux, bruno, fmt.Sprintf("/sessions/%d", ids[port])).Body.String()
		if !strings.Contains(r, "<span>"+nom+"</span>") {
			t.Errorf("relecture de %s sans %q", port, nom)
		}
	}
	for _, x := range []string{"ssh:192.0.2", "FT232R"} {
		if strings.Contains(liste, x) {
			t.Errorf("liste : %q ressort", x)
		}
	}
}

// toutesLesSessions: rights of the shipped technician, plus replaying
// the others' sessions.
func toutesLesSessions() map[string]bool {
	m := droits.Technicien()
	m[droits.SessionsToutes] = true
	return m
}

// Without sessions.toutes, an account only replays its own sessions;
// without sessions.siennes either, none.
func TestSessionsSiennesSeulement(t *testing.T) {
	d, mux := banc(t)
	if _, err := d.DB.Exec(`UPDATE sessions_terminal SET ouverte_par = 2 WHERE boitier_id = 1`); err != nil {
		t.Fatal(err)
	}
	var sienne, autre int64
	d.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE boitier_id = 1`).Scan(&sienne)
	d.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE boitier_id = 2`).Scan(&autre)
	tech := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	voir := func(u *app.Utilisateur, chemin string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", chemin, nil), u), "fr"))
		return w.Code
	}
	if c := voir(tech, fmt.Sprintf("/sessions/%d", sienne)); c != http.StatusOK {
		t.Errorf("sa session : %d", c)
	}
	if c := voir(tech, fmt.Sprintf("/sessions/%d", autre)); c != http.StatusNotFound {
		t.Errorf("session d'un autre : %d", c)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/sessions", nil), tech), "fr"))
	corps := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(corps, fmt.Sprintf(`"/sessions/%d"`, sienne)) || strings.Contains(corps, fmt.Sprintf(`"/sessions/%d"`, autre)) {
		t.Errorf("liste : %d, sa session seule attendue", w.Code)
	}
	sans := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: app.Droits{droits.ConsoleOuvrir: true}, TousSites: true}
	if c := voir(sans, "/sessions"); c != http.StatusForbidden {
		t.Errorf("liste sans le droit : %d", c)
	}
	if c := voir(sans, fmt.Sprintf("/sessions/%d", sienne)); c != http.StatusNotFound {
		t.Errorf("sa session sans le droit : %d", c)
	}
}

// TestPersonnesDesactiveesApres: the person filter keeps a disabled
// account that opened sessions, after the active ones.
func TestPersonnesDesactiveesApres(t *testing.T) {
	d, mux := banc(t)
	enregistrer(t, d, 1, 100, true, []byte("x"), true)
	id := enregistrer(t, d, 1, 200, true, []byte("x"), true)
	d.DB.Exec(`UPDATE sessions_terminal SET ouverte_par = 2 WHERE id = ?`, id)
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 1`)
	r := httptest.NewRequest("GET", "/sessions", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}), "fr"))
	b := w.Body.String()
	b = b[strings.Index(b, `name="user"`):]
	marc, bruno := strings.Index(b, `<option value="2"`), strings.Index(b, `<option value="1"`)
	if marc < 0 || bruno < 0 || bruno < marc {
		t.Errorf("Marc %d, Bruno %d : le désactivé doit suivre les actifs", marc, bruno)
	}
}
