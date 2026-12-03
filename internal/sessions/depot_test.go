package sessions

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

const castLocal = `{"version":2,"width":80,"height":24,"timestamp":1796227200,"title":"console1 · marc"}
[0.100000,"o","SW-ATELIER>"]
`

// jetonBoitier donne au boîtier 1 un jeton d'agent, et à Marc son
// identifiant de technicien, tel que le boîtier le connaît.
func jetonBoitier(t *testing.T, d *app.Deps) string {
	t.Helper()
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET identifiant = 'marc' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET jeton_hash = ? WHERE id = 1`, store.HashJeton("jeton-relais-01")); err != nil {
		t.Fatal(err)
	}
	return "jeton-relais-01"
}

// requeteDepot construit un dépôt multipart.
func requeteDepot(t *testing.T, jeton string, m agentproto.SessionLocale, cast []byte) *http.Request {
	t.Helper()
	var corps bytes.Buffer
	mp := multipart.NewWriter(&corps)
	meta, _ := json.Marshal(m)
	mp.WriteField("meta", string(meta))
	w, _ := mp.CreateFormFile("cast", "20261203T100000Z-console1.cast")
	w.Write(cast)
	mp.Close()
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/sessions", &corps)
	r.Header.Set("Content-Type", mp.FormDataContentType())
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	return r
}

func deposer(d *app.Deps, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	HandlerDepot(d).ServeHTTP(w, r)
	return w
}

var metaMarc = agentproto.SessionLocale{Port: "console1", UtilisateurID: 2, Identifiant: "marc", Debut: 1796227200, Fin: 1796227800, Octets: 11}

func TestDepotSession(t *testing.T) {
	d, mux := banc(t)
	jeton := jetonBoitier(t, d)
	if w := deposer(d, requeteDepot(t, jeton, metaMarc, []byte(castLocal))); w.Code != http.StatusCreated {
		t.Fatalf("dépôt : %d %s", w.Code, w.Body.String())
	}
	var id, boitier, debut, fin, octets int64
	var port, origine, technicien, chemin string
	var ouvertePar *int64
	err := d.DB.QueryRow(`SELECT id, boitier_id, port_id, ouverte_par, debut, fin, octets, origine, technicien, chemin
		FROM sessions_terminal WHERE origine = 'boitier'`).Scan(&id, &boitier, &port, &ouvertePar, &debut, &fin, &octets, &origine, &technicien, &chemin)
	if err != nil {
		t.Fatal(err)
	}
	if boitier != 1 || port != "console1" || ouvertePar == nil || *ouvertePar != 2 || debut != metaMarc.Debut || fin != metaMarc.Fin ||
		octets != metaMarc.Octets || technicien != "marc" {
		t.Errorf("ligne : boîtier %d port %s par %v %d→%d %d %s", boitier, port, ouvertePar, debut, fin, octets, technicien)
	}
	// Chiffré sur le disque, relu en clair par la page du J1.
	brut, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, chemin))
	if err != nil || bytes.Contains(brut, []byte("SW-ATELIER")) {
		t.Fatalf("fichier %s : %v, en clair : %v", chemin, err, bytes.Contains(brut, []byte("SW-ATELIER")))
	}
	w := get(mux, bruno, "/sessions/"+strconv.FormatInt(id, 10)+"/cast")
	if w.Code != http.StatusOK || w.Body.String() != castLocal {
		t.Fatalf("relecture : %d %q", w.Code, w.Body.String())
	}

	// Le même dépôt rejoué (201 perdu en route) ne double pas la session.
	if w := deposer(d, requeteDepot(t, jeton, metaMarc, []byte(castLocal))); w.Code != http.StatusCreated {
		t.Fatalf("second dépôt : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE origine = 'boitier'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d sessions déposées, 1 attendue", n)
	}

	// Un identifiant inconnu du hub : session gardée, sans utilisateur.
	inconnu := metaMarc
	inconnu.UtilisateurID, inconnu.Identifiant, inconnu.Debut = 99, "fantome", metaMarc.Debut+3600
	inconnu.Fin = inconnu.Debut + 60
	if w := deposer(d, requeteDepot(t, jeton, inconnu, []byte(castLocal))); w.Code != http.StatusCreated {
		t.Fatalf("dépôt inconnu : %d", w.Code)
	}
	var par *int64
	d.DB.QueryRow(`SELECT ouverte_par FROM sessions_terminal WHERE technicien = 'fantome'`).Scan(&par)
	if par != nil {
		t.Errorf("session attribuée à %d", *par)
	}
}

func TestDepotSansJeton(t *testing.T) {
	d, _ := banc(t)
	jetonBoitier(t, d)
	for _, jeton := range []string{"", "mauvais", strings.Repeat("x", 300)} {
		w := deposer(d, requeteDepot(t, jeton, metaMarc, []byte(castLocal)))
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "revoque") {
			t.Errorf("jeton %q : %d %q", jeton, w.Code, w.Body.String())
		}
	}
	// Boîtier révoqué : refusé aussi, avec {"erreur":"revoque"} comme la
	// passerelle, pour que l'agent se déprovisionne.
	d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 1`)
	if w := deposer(d, requeteDepot(t, "jeton-relais-01", metaMarc, []byte(castLocal))); w.Code != http.StatusUnauthorized ||
		strings.TrimSpace(w.Body.String()) != `{"erreur":"revoque"}` || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("révoqué : %d %q", w.Code, w.Body.String())
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE origine = 'boitier'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions déposées sans jeton valable", n)
	}
}

func TestDepotTropGros(t *testing.T) {
	d, _ := banc(t)
	jeton := jetonBoitier(t, d)
	avant := limiteDepot
	limiteDepot = 4096
	defer func() { limiteDepot = avant }()
	w := deposer(d, requeteDepot(t, jeton, metaMarc, bytes.Repeat([]byte("x"), 8192)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("%d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE origine = 'boitier'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions déposées", n)
	}
	if limiteDepot != 4096 || avant != 64<<20 {
		t.Errorf("limite de %d octets, 64 Mio attendus", avant)
	}
}

func TestDepotMalForme(t *testing.T) {
	d, _ := banc(t)
	jeton := jetonBoitier(t, d)
	for nom, m := range map[string]agentproto.SessionLocale{
		"sans port":     {Debut: 1796227200, Fin: 1796227800},
		"sans début":    {Port: "console1", Fin: 1796227800},
		"fin avant":     {Port: "console1", Debut: 1796227800, Fin: 1796227200},
		"port invalide": {Port: "../../etc", Debut: 1796227200, Fin: 1796227800},
	} {
		if w := deposer(d, requeteDepot(t, jeton, m, []byte(castLocal))); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", nom, w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/sessions", io.NopCloser(strings.NewReader("pas du multipart")))
	r.Header.Set("Authorization", "Bearer "+jeton)
	if w := deposer(d, r); w.Code != http.StatusBadRequest {
		t.Errorf("corps illisible : %d", w.Code)
	}
}
