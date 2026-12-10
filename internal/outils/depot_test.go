package outils

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/store"
)

// pcapFactice stands in for a capture: the hub does not read its content.
var pcapFactice = append([]byte{0x0a, 0x0d, 0x0d, 0x0a}, []byte("trafic du client : mot de passe telnet en clair")...)

func empreinte(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// jetons gives boxes 1 and 2 their agent token.
func (b *banc) jetons() {
	b.t.Helper()
	for id, j := range map[int64]string{1: "jeton-relais-01", 2: "jeton-relais-02"} {
		if _, err := b.d.DB.Exec(`UPDATE boitiers SET jeton_hash = ? WHERE id = ?`, store.HashJeton(j), id); err != nil {
			b.t.Fatal(err)
		}
	}
}

func deposer(b *banc, jeton, outil, sha string, corps []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/captures?outil="+url.QueryEscape(outil), bytes.NewReader(corps))
	r.Header.Set("Content-Type", "application/vnd.tcpdump.pcap")
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	if sha != "" {
		r.Header.Set(agentproto.EnteteSHA256, sha)
	}
	return servir(HandlerCaptures(b.d), r)
}

func (b *banc) nombreCaptures() int {
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM captures`).Scan(&n)
	return n
}

// lancerCapture launches a capture as Léa (passkey session).
func (b *banc) lancerCapture() string {
	return b.lancer(lea, 1, "capture", url.Values{"interface": {"eth0"}, "duree": {"60"}})
}

// TestCaptureDeposee: token, tool, hash and size are checked; a wrong
// hash keeps nothing; a replayed drop returns 201 without duplicating the
// capture.
func TestCaptureDeposee(t *testing.T) {
	b := nouveauBanc(t)
	b.jetons()
	id := b.lancerCapture()
	ping := b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	bonne := empreinte(pcapFactice)
	cas := []struct {
		nom, jeton, outil, sha string
		code                   int
	}{
		{"sans jeton", "", id, bonne, http.StatusUnauthorized},
		{"jeton inconnu", "jeton-inconnu", id, bonne, http.StatusUnauthorized},
		{"autre boîtier", "jeton-relais-02", id, bonne, http.StatusNotFound},
		{"outil inconnu", "jeton-relais-01", "o-inconnu", bonne, http.StatusNotFound},
		{"pas une capture", "jeton-relais-01", ping, bonne, http.StatusNotFound},
		{"sans empreinte", "jeton-relais-01", id, "", http.StatusBadRequest},
		{"empreinte mal formée", "jeton-relais-01", id, "zz", http.StatusBadRequest},
		{"empreinte fausse", "jeton-relais-01", id, empreinte([]byte("autre")), http.StatusBadRequest},
	}
	for _, c := range cas {
		if w := deposer(b, c.jeton, c.outil, c.sha, pcapFactice); w.Code != c.code {
			t.Errorf("%s : %d %s", c.nom, w.Code, w.Body.String())
		}
		if n := b.nombreCaptures(); n != 0 {
			t.Fatalf("%s : %d capture(s) gardée(s)", c.nom, n)
		}
	}
	if w := deposer(b, "jeton-relais-01", id, bonne, pcapFactice); w.Code != http.StatusCreated {
		t.Fatalf("dépôt : %d %s", w.Code, w.Body.String())
	}
	if w := deposer(b, "jeton-relais-01", id, bonne, pcapFactice); w.Code != http.StatusCreated {
		t.Fatalf("reprise : %d", w.Code)
	}
	if n := b.nombreCaptures(); n != 1 {
		t.Fatalf("%d captures", n)
	}
	var taille int64
	var sha, nom string
	b.d.DB.QueryRow(`SELECT taille, sha256, nom FROM captures WHERE outil_id = ?`, id).Scan(&taille, &sha, &nom)
	if taille != int64(len(pcapFactice)) || sha != bonne || !strings.HasSuffix(nom, ".pcapng") || !strings.HasPrefix(nom, "Relais-01") {
		t.Fatalf("capture : %d %s %s", taille, sha, nom)
	}
	// Name dated in the hub's time zone (Europe/Paris by default), not in UTC.
	var lance int64
	b.d.DB.QueryRow(`SELECT lance_le FROM outils_executions WHERE id = ?`, id).Scan(&lance)
	paris, _ := time.LoadLocation("Europe/Paris")
	if veut := "Relais-01-" + time.Unix(lance, 0).In(paris).Format("20060102T150405") + "-" + id + ".pcapng"; nom != veut {
		t.Fatalf("nom %q, attendu %q", nom, veut)
	}
}

// TestCaptureTropGrosse: a body announced beyond 200 MiB is refused
// outright; a body that exceeds it without announcing it too, without
// keeping anything.
func TestCaptureTropGrosse(t *testing.T) {
	avant := tailleMaxDepot
	tailleMaxDepot = 16
	t.Cleanup(func() { tailleMaxDepot = avant })
	b := nouveauBanc(t)
	b.jetons()
	id := b.lancerCapture()
	if w := deposer(b, "jeton-relais-01", id, empreinte(pcapFactice), pcapFactice); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("annoncé : %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/captures?outil="+id, io.MultiReader(bytes.NewReader(pcapFactice)))
	r.ContentLength = -1
	r.Header.Set("Authorization", "Bearer jeton-relais-01")
	r.Header.Set(agentproto.EnteteSHA256, empreinte(pcapFactice))
	if w := servir(HandlerCaptures(b.d), r); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("non annoncé : %d", w.Code)
	}
	if n := b.nombreCaptures(); n != 0 {
		t.Fatalf("%d captures", n)
	}
}

// TestCaptureChiffree: the capture is encrypted at rest, downloaded in
// clear as an attachment (logged) and goes into the backups like the
// console recordings.
func TestCaptureChiffree(t *testing.T) {
	b := nouveauBanc(t)
	b.jetons()
	id := b.lancerCapture()
	if w := deposer(b, "jeton-relais-01", id, empreinte(pcapFactice), pcapFactice); w.Code != http.StatusCreated {
		t.Fatalf("dépôt : %d", w.Code)
	}
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: id, Capture: true, Resultat: &agentproto.ResultatOutil{Type: "capture", Debut: 1, Fin: 61}})
	var chemin string
	b.d.DB.QueryRow(`SELECT chemin FROM captures WHERE outil_id = ?`, id).Scan(&chemin)
	brut, err := os.ReadFile(filepath.Join(b.d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(brut, []byte("mot de passe")) {
		t.Fatal("capture en clair sur le disque")
	}

	page := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools/runs/"+id, nil)).Body.String()
	if !strings.Contains(page, `action="/devices/1/tools/runs/`+id+`/capture"`) {
		t.Fatal("page sans téléchargement")
	}
	w := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools/runs/"+id+"/capture", nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pcapFactice) {
		t.Fatalf("téléchargement : %d", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, ".pcapng") {
		t.Fatalf("Content-Disposition %q", cd)
	}
	if j := b.journal("tools.audit.capture_downloaded"); len(j) != 1 {
		t.Fatalf("journal %q", j)
	}

	b.d.Cfg.Sauvegardes = t.TempDir()
	a, err := sauvegardes.Creer(context.Background(), b.d, sauvegardes.Systeme)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(filepath.Join(b.d.Cfg.Sauvegardes, a.Nom))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	trouve := false
	for _, f := range z.File {
		trouve = trouve || f.Name == "data/"+chemin
		if strings.Contains(f.Name, ".depot-") {
			t.Errorf("dépôt temporaire sauvegardé : %s", f.Name)
		}
	}
	if !trouve {
		t.Fatalf("capture %s absente de la sauvegarde", chemin)
	}
}

// TestCaptureAbsente: without a dropped capture, no download.
func TestCaptureAbsente(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancerCapture()
	if w := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools/runs/"+id+"/capture", nil)); w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
}

// TestTelechargementElevation: downloading a capture requires elevation,
// like launching it: it is customer traffic. A TOTP session without a
// token is refused and nothing is logged; with a valid token as a
// parameter (GET form [data-elevation]), the capture goes out.
func TestTelechargementElevation(t *testing.T) {
	b := nouveauBanc(t)
	b.jetons()
	id := b.lancerCapture()
	if w := deposer(b, "jeton-relais-01", id, empreinte(pcapFactice), pcapFactice); w.Code != http.StatusCreated {
		t.Fatalf("dépôt : %d", w.Code)
	}
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: id, Capture: true, Resultat: &agentproto.ResultatOutil{Type: "capture", Debut: 1, Fin: 61}})
	c := b.session(lea.ID, "totp")
	h := b.hubSession(lea, c)
	cible := "/devices/1/tools/runs/" + id + "/capture"
	if w := servir(h, httptest.NewRequest("GET", cible, nil)); w.Code != http.StatusForbidden || bytes.Contains(w.Body.Bytes(), pcapFactice) {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if j := b.journal("tools.audit.capture_downloaded"); len(j) != 0 {
		t.Fatalf("journal %q", j)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton("jeton-eleve"), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := servir(h, httptest.NewRequest("GET", cible+"?elevation=jeton-eleve", nil)); w.Code != http.StatusForbidden {
		t.Fatalf("jeton dans l'adresse : %d", w.Code)
	}
	r := httptest.NewRequest("POST", cible, strings.NewReader("elevation=jeton-eleve"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := servir(h, r); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pcapFactice) {
		t.Fatalf("avec élévation : %d", w.Code)
	}
	page := servir(h, httptest.NewRequest("GET", "/devices/1/tools/runs/"+id, nil)).Body.String()
	if !strings.Contains(page, `action="`+cible+`" data-elevation`) {
		t.Fatal("téléchargement sans formulaire [data-elevation]")
	}
}

// TestDepotsConcurrents: two drops of the same execution that both pass
// the "already kept" check only keep one capture; the unique index
// captures(outil_id, boitier_id) refuses the second with 409 and its
// encrypted file is set aside, not filed.
func TestDepotsConcurrents(t *testing.T) {
	b := nouveauBanc(t)
	b.jetons()
	id := b.lancerCapture()
	autre := []byte("autre trafic")
	avantEnregistrer = func() {
		avantEnregistrer = func() {}
		if w := deposer(b, "jeton-relais-01", id, empreinte(autre), autre); w.Code != http.StatusCreated {
			t.Errorf("dépôt concurrent : %d", w.Code)
		}
	}
	t.Cleanup(func() { avantEnregistrer = func() {} })
	if w := deposer(b, "jeton-relais-01", id, empreinte(pcapFactice), pcapFactice); w.Code != http.StatusConflict {
		t.Fatalf("second dépôt : %d %s", w.Code, w.Body.String())
	}
	if n := b.nombreCaptures(); n != 1 {
		t.Fatalf("%d captures", n)
	}
	echecs, _ := filepath.Glob(filepath.Join(b.d.Cfg.Donnees, "captures", "1", ".depot-*.echec"))
	if len(echecs) != 1 {
		t.Fatalf("dépôts mis de côté : %v", echecs)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO captures (outil_id, boitier_id) VALUES (?, 1)`, id); err == nil {
		t.Fatal("index unique absent")
	}
}
