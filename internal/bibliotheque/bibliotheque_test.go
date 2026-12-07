package bibliotheque

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	admin      = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	technicien = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

// hub rend des dépendances de test, avec Bruno (admin) et Léa
// (technicienne) en base, et le routeur du paquet.
func hub(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := apptest.Deps(t)
	for _, u := range []*app.Utilisateur{admin, technicien} {
		if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (?, ?, ?, ?, 'x', ?)`,
			u.ID, strings.ToLower(u.Nom)+"@example.test", u.Nom, u.Role, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux
}

func servir(mux http.Handler, r *http.Request, u *app.Utilisateur) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

func poster(mux http.Handler, chemin string, v url.Values, u *app.Utilisateur) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return servir(mux, r, u)
}

func dossier(t *testing.T, d *app.Deps, parent *int64, nom string) int64 {
	t.Helper()
	id, err := CreerDossier(context.Background(), d, parent, nom)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// multipartEnvoi écrit un formulaire d'envoi complet : dossier, type, puis
// le fichier, dans cet ordre comme le navigateur.
func multipartEnvoi(w io.Writer, dossierID int64, nom string, contenu io.Reader) (string, error) {
	mw := multipart.NewWriter(w)
	mw.WriteField("dossier", strconv.FormatInt(dossierID, 10))
	mw.WriteField("type", "Image système")
	mw.WriteField("compatibilite", "C9200, C9200L")
	fw, err := mw.CreateFormFile("fichier", nom)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(fw, contenu); err != nil {
		return "", err
	}
	return mw.FormDataContentType(), mw.Close()
}

func requeteEnvoi(t *testing.T, dossierID int64, nom string, contenu []byte) *http.Request {
	t.Helper()
	var corps bytes.Buffer
	ct, err := multipartEnvoi(&corps, dossierID, nom, bytes.NewReader(contenu))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/library/files", &corps)
	r.Header.Set("Content-Type", ct)
	return r
}

func aleatoire(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func entrees(t *testing.T, dir string) []string {
	t.Helper()
	l, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var noms []string
	for _, e := range l {
		noms = append(noms, e.Name())
	}
	return noms
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEnvoiEtTelechargement(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	clair := aleatoire(t, 3<<20)

	w := servir(mux, requeteEnvoi(t, cisco, "cat9k_lite_iosxe.17.12.05.SPA.bin", clair), admin)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d %s", w.Code, w.Body.String())
	}

	var id, taille int64
	var nom, s512, s5, typ, compat, chemin string
	if err := d.DB.QueryRow(`SELECT id, nom, taille, sha512, md5, type, compatibilite, chemin FROM fichiers WHERE dossier_id = ?`, cisco).
		Scan(&id, &nom, &taille, &s512, &s5, &typ, &compat, &chemin); err != nil {
		t.Fatal(err)
	}
	h512, h5 := sha512.Sum512(clair), md5.Sum(clair)
	if nom != "cat9k_lite_iosxe.17.12.05.SPA.bin" || taille != int64(len(clair)) || typ != "Image système" || compat != "C9200, C9200L" {
		t.Errorf("ligne : %q %d %q %q", nom, taille, typ, compat)
	}
	if s512 != hex.EncodeToString(h512[:]) || s5 != hex.EncodeToString(h5[:]) {
		t.Errorf("empreintes : %s %s", s512, s5)
	}
	if chemin != filepath.Join("bibliotheque", strconv.FormatInt(id, 10)+".rlv") {
		t.Errorf("chemin %q", chemin)
	}
	surDisque, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, chemin))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(surDisque, clair[:4096]) {
		t.Error("le fichier sur disque contient le clair")
	}
	if l := entrees(t, filepath.Join(d.Cfg.Donnees, "tmp")); len(l) != 0 {
		t.Errorf("temporaires restants : %v", l)
	}

	// La liste montre le MD5 d'une image système.
	liste := servir(mux, httptest.NewRequest("GET", "/library?folder="+strconv.FormatInt(cisco, 10), nil), technicien).Body.String()
	if !strings.Contains(liste, `<td class="hide-s mono">`+s5+`</td>`) {
		t.Error("MD5 absent de la liste")
	}

	w = servir(mux, httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10)+"/download", nil), technicien)
	if w.Code != 200 {
		t.Fatalf("téléchargement : %d", w.Code)
	}
	if !bytes.Equal(w.Body.Bytes(), clair) {
		t.Error("contenu téléchargé différent du clair")
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "cat9k_lite_iosxe.17.12.05.SPA.bin") {
		t.Errorf("Content-Disposition %q", cd)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = ?`, technicien.ID, "library.audit.downloaded"); n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
}

func TestEnvoiInterrompu(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	var corps bytes.Buffer
	ct, err := multipartEnvoi(&corps, cisco, "gros.bin", bytes.NewReader(aleatoire(t, 3<<20)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/library/files", bytes.NewReader(corps.Bytes()[:corps.Len()/2]))
	r.Header.Set("Content-Type", ct)
	if w := servir(mux, r, admin); w.Code < 400 {
		t.Fatalf("envoi coupé accepté : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 0 {
		t.Errorf("%d ligne(s) en base", n)
	}
	if l := entrees(t, filepath.Join(d.Cfg.Donnees, "bibliotheque")); len(l) != 0 {
		t.Errorf("bibliotheque/ : %v", l)
	}
	l := entrees(t, filepath.Join(d.Cfg.Donnees, "tmp"))
	if len(l) != 1 || !strings.HasPrefix(l[0], "abandon-") {
		t.Errorf("tmp/ : %v", l)
	}
}

func TestEnvoiTropGros(t *testing.T) {
	d, mux := hub(t)
	d.Cfg.TailleMaxEnvoi = 1 << 20
	cisco := dossier(t, d, nil, "Cisco")
	if w := servir(mux, requeteEnvoi(t, cisco, "gros.bin", aleatoire(t, 2<<20)), admin); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 0 {
		t.Errorf("%d ligne(s) en base", n)
	}
	if l := entrees(t, filepath.Join(d.Cfg.Donnees, "bibliotheque")); len(l) != 0 {
		t.Errorf("bibliotheque/ : %v", l)
	}
}

// TestEnvoiEnFlux vérifie que la mémoire allouée pendant un envoi ne
// dépend pas de la taille du fichier.
func TestEnvoiEnFlux(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	const taille = 64 << 20
	bloc := aleatoire(t, 64<<10)

	lp, ep := io.Pipe()
	ct := make(chan string, 1)
	go func() {
		mw := multipart.NewWriter(ep)
		ct <- mw.FormDataContentType()
		mw.WriteField("dossier", strconv.FormatInt(cisco, 10))
		mw.WriteField("type", "Image système")
		fw, _ := mw.CreateFormFile("fichier", "image.bin")
		for range taille / len(bloc) {
			if _, err := fw.Write(bloc); err != nil {
				ep.CloseWithError(err)
				return
			}
		}
		ep.CloseWithError(mw.Close())
	}()
	r := httptest.NewRequest("POST", "/library/files", lp)
	r.Header.Set("Content-Type", <-ct)

	runtime.GC()
	var avant, apres runtime.MemStats
	runtime.ReadMemStats(&avant)
	w := servir(mux, r, admin)
	runtime.ReadMemStats(&apres)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d", w.Code)
	}
	alloue := apres.TotalAlloc - avant.TotalAlloc
	t.Logf("%d Kio alloués pour %d Mio envoyés", alloue>>10, taille>>20)
	if alloue > 16<<20 {
		t.Errorf("%d Mio alloués pour un envoi de %d Mio", alloue>>20, taille>>20)
	}
}

func TestNomDangereux(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	if w := servir(mux, requeteEnvoi(t, cisco, "../x.bin", []byte("abc")), admin); w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d", w.Code)
	}
	var nom string
	if err := d.DB.QueryRow(`SELECT nom FROM fichiers`).Scan(&nom); err != nil {
		t.Fatal(err)
	}
	if nom != "x.bin" {
		t.Errorf("nom %q", nom)
	}

	for brut, attendu := range map[string]string{
		`..\..\y.bin`:            "y.bin",
		"a/b/z.bin":              "z.bin",
		"..":                     "",
		"":                       "",
		"x\x00.bin":              "",
		strings.Repeat("é", 200): strings.Repeat("é", 200),
		strings.Repeat("é", 201): "",
		"  Catalyst 9200  ":      "Catalyst 9200",
	} {
		got, err := nettoyerNom(brut)
		if attendu == "" {
			if err == nil {
				t.Errorf("%q accepté : %q", brut, got)
			}
			continue
		}
		if err != nil || got != attendu {
			t.Errorf("%q : %q, %v", brut, got, err)
		}
	}
}

func TestDoublon(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	if w := servir(mux, requeteEnvoi(t, cisco, "a.bin", []byte("un")), admin); w.Code != http.StatusSeeOther {
		t.Fatalf("premier envoi : %d", w.Code)
	}
	w := servir(mux, requeteEnvoi(t, cisco, "a.bin", []byte("deux")), admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Errorf("fichier en double : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 1 {
		t.Errorf("%d fichiers", n)
	}

	w = poster(mux, "/library/folders", url.Values{"nom": {"Cisco"}}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Errorf("dossier en double : %d", w.Code)
	}
	ubnt := dossier(t, d, nil, "Ubiquiti")
	w = poster(mux, "/library/folders/"+strconv.FormatInt(ubnt, 10)+"/rename", url.Values{"nom": {"Cisco"}}, admin)
	if w.Code != http.StatusConflict {
		t.Errorf("renommage en double : %d", w.Code)
	}
}

func TestDeplacerDansDescendant(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	cat := dossier(t, d, &cisco, "Catalyst 9200")
	lite := dossier(t, d, &cat, "Lite")
	for _, cible := range []int64{cisco, cat, lite} {
		w := poster(mux, "/library/folders/"+strconv.FormatInt(cisco, 10)+"/move",
			url.Values{"parent": {strconv.FormatInt(cible, 10)}}, admin)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Déplacement impossible") {
			t.Errorf("vers %d : %d", cible, w.Code)
		}
	}
	// Remonter un sous-dossier à la racine reste permis.
	w := poster(mux, "/library/folders/"+strconv.FormatInt(lite, 10)+"/move", url.Values{"parent": {""}}, admin)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("vers la racine : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id IS NULL`, lite); n != 1 {
		t.Error("dossier non déplacé")
	}
}

func TestTechnicienLectureSeule(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	ubnt := dossier(t, d, nil, "Ubiquiti")
	id, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("contenu"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := "/library/files/" + strconv.FormatInt(id, 10)
	c := "/library/folders/" + strconv.FormatInt(cisco, 10)

	for _, chemin := range []string{"/library/folders", c + "/rename", c + "/move", f, f + "/move"} {
		v := url.Values{"nom": {"Autre"}, "parent": {strconv.FormatInt(ubnt, 10)}, "dossier": {strconv.FormatInt(ubnt, 10)}, "type": {"Autre"}}
		if w := poster(mux, chemin, v, technicien); w.Code != http.StatusForbidden {
			t.Errorf("POST %s : %d", chemin, w.Code)
		}
	}
	if w := servir(mux, requeteEnvoi(t, cisco, "b.bin", []byte("x")), technicien); w.Code != http.StatusForbidden {
		t.Errorf("envoi : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 1 {
		t.Errorf("%d fichiers", n)
	}

	for _, chemin := range []string{"/library", "/library?folder=" + strconv.FormatInt(cisco, 10), f, f + "/download"} {
		w := servir(mux, httptest.NewRequest("GET", chemin, nil), technicien)
		if w.Code != 200 {
			t.Errorf("GET %s : %d", chemin, w.Code)
		}
	}
}

func TestPageBibliotheque(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	cat := dossier(t, d, &cisco, "Catalyst 9200")
	if _, err := AjouterFichier(context.Background(), d, cat, "cat9k.bin", strings.NewReader("x"), admin.ID); err != nil {
		t.Fatal(err)
	}
	w := servir(mux, httptest.NewRequest("GET", "/library?folder="+strconv.FormatInt(cat, 10), nil), admin)
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	corps := w.Body.String()
	for _, attendu := range []string{"Cisco", "Catalyst 9200", "cat9k.bin", "Nouveau dossier", "Ajouter un fichier", "Espace disque"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(corps, "Sur les boîtiers") {
		t.Error("colonne « Sur les boîtiers » présente")
	}
	if w := servir(mux, httptest.NewRequest("GET", "/library?folder=999", nil), admin); w.Code != 404 {
		t.Errorf("dossier inconnu : %d", w.Code)
	}
}

func TestMetadonneesEtDeplacementFichier(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	outils := dossier(t, d, nil, "Outils")
	id, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("x"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := "/library/files/" + strconv.FormatInt(id, 10)
	w := poster(mux, f, url.Values{"type": {"Firmware"}, "compatibilite": {"C1100"}, "notes": {"ROMMON ≥ 17.6"}}, admin)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("métadonnées : %d", w.Code)
	}
	if w := poster(mux, f, url.Values{"type": {"Inventé"}}, admin); w.Code != http.StatusBadRequest {
		t.Errorf("type inconnu : %d", w.Code)
	}
	if w := poster(mux, f+"/move", url.Values{"dossier": {strconv.FormatInt(outils, 10)}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("déplacement : %d", w.Code)
	}
	var typ, compat, notes string
	var dossierID int64
	if err := d.DB.QueryRow(`SELECT type, compatibilite, notes, dossier_id FROM fichiers WHERE id = ?`, id).Scan(&typ, &compat, &notes, &dossierID); err != nil {
		t.Fatal(err)
	}
	if typ != "Firmware" || compat != "C1100" || notes != "ROMMON ≥ 17.6" || dossierID != outils {
		t.Errorf("%q %q %q %d", typ, compat, notes, dossierID)
	}
	w = servir(mux, httptest.NewRequest("GET", f, nil), admin)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "ROMMON ≥ 17.6") {
		t.Errorf("page fichier : %d", w.Code)
	}
	if w := servir(mux, httptest.NewRequest("GET", "/library/files/999", nil), admin); w.Code != 404 {
		t.Errorf("fichier inconnu : %d", w.Code)
	}
}

// TestDossierAnglais : le dossier courant se donne par ?folder= ; liens et
// redirections l'utilisent ; l'ancien ?dossier= n'est plus lu.
func TestDossierAnglais(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	cat := dossier(t, d, &cisco, "Catalyst 9200")
	id, err := AjouterFichier(context.Background(), d, cat, "cat9k.bin", strings.NewReader("x"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := strconv.FormatInt(cat, 10)
	corps := servir(mux, httptest.NewRequest("GET", "/library?folder="+c, nil), admin).Body.String()
	if !strings.Contains(corps, "cat9k.bin") {
		t.Error("?folder= ignoré")
	}
	if !strings.Contains(corps, `href="/library?folder=`+strconv.FormatInt(cisco, 10)+`"`) || strings.Contains(corps, "dossier=") {
		t.Error("liens de l'arbre sans ?folder=")
	}
	if strings.Contains(servir(mux, httptest.NewRequest("GET", "/library?dossier="+c, nil), admin).Body.String(), "cat9k.bin") {
		t.Error("?dossier= encore lu")
	}
	page := servir(mux, httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10), nil), admin).Body.String()
	if !strings.Contains(page, `href="/library?folder=`+c+`"`) {
		t.Error("fil de la page fichier sans ?folder=")
	}
	w := poster(mux, "/library/folders", url.Values{"parent": {c}, "nom": {"Images"}}, admin)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/library?folder=") {
		t.Errorf("création : %d, Location %q", w.Code, loc)
	}
	if loc := poster(mux, "/library/folders/"+c+"/rename", url.Values{"nom": {"C9200"}}, admin).Header().Get("Location"); loc != "/library?folder="+c {
		t.Errorf("renommage : Location %q", loc)
	}
}

// TestBibliothequeLangues : la page suit la langue de la requête, types de
// fichier compris.
func TestBibliothequeLangues(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	if _, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("x"), admin.ID); err != nil {
		t.Fatal(err)
	}
	for langue, attendus := range map[string][]string{
		"en": {"Library", "New folder", "Add a file", "System image"},
		"es": {"Biblioteca", "Nueva carpeta", "Añadir un archivo", "Imagen de sistema"},
	} {
		r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/library?folder="+strconv.FormatInt(cisco, 10), nil), admin), langue)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		corps := w.Body.String()
		for _, m := range attendus {
			if !strings.Contains(corps, m) {
				t.Errorf("%s : %q absent", langue, m)
			}
		}
		if !strings.Contains(corps, `<option value="Image système">`) {
			t.Errorf("%s : valeur du type traduite", langue)
		}
	}
}

// TestEnvoiVersBoitier : depuis la page d'un fichier, on le prépare sur un
// boîtier visible et en ligne ; son état s'affiche ensuite dans la liste
// « Boîtiers ». Un technicien ne voit ni ne vise un boîtier d'un autre site.
func TestEnvoiVersBoitier(t *testing.T) {
	d, mux := hub(t)
	lea := &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (3, 'lea3@example.test', 'Lea', 'technicien', 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 1)`,
		`INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (4, 'Relais-04', 1, 0), (2, 'Relais-02', 2, 0), (5, 'Relais-05', 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(4)
	fa.Connecter(2)
	cisco := dossier(t, d, nil, "Cisco")
	id, err := AjouterFichier(context.Background(), d, cisco, "c9200.bin", strings.NewReader("contenu"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := "/library/files/" + strconv.FormatInt(id, 10)

	b := servir(mux, httptest.NewRequest("GET", f, nil), lea).Body.String()
	if !strings.Contains(b, `<option value="4">Relais-04</option>`) {
		t.Errorf("Relais-04 absent du choix :\n%s", b)
	}
	if strings.Contains(b, "Relais-02") || strings.Contains(b, "Relais-05") {
		t.Error("boîtier d'un autre site ou hors ligne proposé")
	}

	if w := poster(mux, f+"/send", url.Values{"boitier": {"2"}, "duree": {"2"}}, lea); w.Code != http.StatusNotFound {
		t.Errorf("autre site : %d", w.Code)
	}
	if w := poster(mux, f+"/send", url.Values{"boitier": {"5"}, "duree": {"2"}}, lea); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "hors ligne") {
		t.Errorf("hors ligne : %d", w.Code)
	}
	if w := poster(mux, f+"/send", url.Values{"boitier": {"4"}, "duree": {"3"}}, lea); w.Code != http.StatusBadRequest {
		t.Errorf("durée hors liste : %d", w.Code)
	}
	if len(fa.Envois()) != 0 {
		t.Fatalf("envois : %+v", fa.Envois())
	}
	if w := poster(mux, f+"/send", url.Values{"boitier": {"4"}, "duree": {"8"}}, lea); w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d\n%s", w.Code, w.Body)
	}
	if e := fa.Envois(); len(e) != 1 || e[0].BoitierID != 4 || e[0].Message.Type != agentproto.TFichierPreparer {
		t.Fatalf("envois : %+v", e)
	}
	if b := servir(mux, httptest.NewRequest("GET", f, nil), lea).Body.String(); !strings.Contains(b, "Relais-04") || !strings.Contains(b, "En cours") {
		t.Errorf("état en cours absent :\n%s", b)
	}
	pret, _ := agentproto.Nouveau(agentproto.TFichierPret, agentproto.FichierPret{ID: id, Nom: "c9200.bin"})
	fa.Recevoir(4, pret)
	if b := servir(mux, httptest.NewRequest("GET", f, nil), lea).Body.String(); !strings.Contains(b, "Prêt") {
		t.Errorf("état prêt absent :\n%s", b)
	}
}

// --- Sources ---

const configAcces = "hostname acces\n!\nend\n"

const manifesteAcces = `nom: Switch d'accès
fichier: switch-acces.cfg
type: config
compatibilite: [Catalyst 2960-X]
notes: À adapter avant envoi.
`

// elementFichier déclare une source, active ou non, qui porte une
// configuration, avec ses données chiffrées comme après une synchronisation.
func elementFichier(t *testing.T, d *app.Deps, nom string, active bool) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO sources (nom, type, url, active, revision) VALUES (?, 'archive', 'https://depot.example.test/c.tar.gz', ?, 'r1')`,
		nom, active)
	if err != nil {
		t.Fatal(err)
	}
	source, _ := res.LastInsertId()
	h512, h5 := sha512.Sum512([]byte(configAcces)), md5.Sum([]byte(configAcces))
	res, err = d.DB.Exec(`INSERT INTO source_elements (source_id, type, chemin, nom, manifeste, taille, sha512, md5, revision)
		VALUES (?, 'fichier', 'configs/cisco/ios/switch-acces/switch-acces.cfg', 'Switch d''accès', ?, ?, ?, ?, 'abc123')`,
		source, manifesteAcces, len(configAcces), hex.EncodeToString(h512[:]), hex.EncodeToString(h5[:]))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	donnees := filepath.Join("sources", strconv.FormatInt(source, 10), strconv.FormatInt(id, 10)+".rlv")
	if err := os.MkdirAll(filepath.Join(d.Cfg.Donnees, filepath.Dir(donnees)), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(d.Cfg.Donnees, donnees))
	if err != nil {
		t.Fatal(err)
	}
	w, err := d.Cles.Ecrivain(f)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(w, configAcces)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := d.DB.Exec(`UPDATE source_elements SET donnees = ? WHERE id = ?`, filepath.ToSlash(donnees), id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestBibliothequeSansSources : la bibliothèque ne montre que les
// dossiers de l'utilisateur, jamais les fichiers d'une source.
func TestBibliothequeSansSources(t *testing.T) {
	d, mux := hub(t)
	dossier(t, d, nil, "Cisco")
	elementFichier(t, d, "Atelier", true)
	corps := servir(mux, httptest.NewRequest("GET", "/library", nil), technicien).Body.String()
	if !strings.Contains(corps, "Cisco") {
		t.Fatalf("dossier de l'utilisateur absent\n%s", corps)
	}
	for _, m := range []string{"Atelier", "cisco/ios", "?source=", "/library/sources/", "/scripts/files"} {
		if strings.Contains(corps, m) {
			t.Errorf("bibliothèque : %q présent", m)
		}
	}
}

// TestAnciennesAdressesSources : les adresses d'une source dans la
// bibliothèque mènent à sa place dans Scripts › Fichiers.
func TestAnciennesAdressesSources(t *testing.T) {
	d, mux := hub(t)
	element := elementFichier(t, d, "Atelier", true)
	var source int64
	d.DB.QueryRow(`SELECT source_id FROM source_elements WHERE id = ?`, element).Scan(&source)
	for ancienne, cible := range map[string]string{
		"/library?source=" + id(source):                       "/scripts/files?o=" + id(source),
		"/library?source=" + id(source) + "&path=cisco%2Fios": "/scripts/files?o=" + id(source) + "&path=cisco%2Fios",
		"/library/sources/" + id(element):                     "/scripts/files/" + id(element),
	} {
		w := servir(mux, httptest.NewRequest("GET", ancienne, nil), technicien)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != cible {
			t.Errorf("%s : %d %q, %q attendu", ancienne, w.Code, w.Header().Get("Location"), cible)
		}
	}
	w := poster(mux, "/library/sources/"+id(element)+"/copy", url.Values{"dossier": {"1"}}, admin)
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "/scripts/files/"+id(element)+"/copy" {
		t.Errorf("copie : %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := servir(mux, httptest.NewRequest("GET", "/library?source=x", nil), technicien); w.Code != http.StatusNotFound {
		t.Errorf("source illisible : %d", w.Code)
	}
}

// TestFichiersDesSources : Scripts › Fichiers montre les fichiers des
// sources actives en lecture seule, par source et dossier ; chacun se
// télécharge et se copie (admin) dans la bibliothèque.
func TestFichiersDesSources(t *testing.T) {
	d, mux := hub(t)
	dossier(t, d, nil, "Cisco")
	element := elementFichier(t, d, "Atelier", true)
	var source int64
	d.DB.QueryRow(`SELECT source_id FROM source_elements WHERE id = ?`, element).Scan(&source)

	w := servir(mux, httptest.NewRequest("GET", "/scripts/files", nil), technicien)
	corps := w.Body.String()
	if w.Code != 200 || !strings.Contains(corps, `href="/scripts/files?o=`+id(source)+`&amp;path=cisco%2Fios"`) ||
		!strings.Contains(corps, `href="/scripts/files/`+id(element)+`"`) || !strings.Contains(corps, `aria-current="page">Fichiers`) {
		t.Fatalf("liste : %d\n%s", w.Code, corps)
	}
	if strings.Contains(corps, `action="/library/files"`) {
		t.Error("envoi proposé dans une source")
	}
	w = servir(mux, httptest.NewRequest("GET", "/scripts/files?o="+id(source)+"&path=cisco%2Fios", nil), technicien)
	if corps = w.Body.String(); w.Code != 200 || !strings.Contains(corps, "Switch d&#39;accès") {
		t.Fatalf("dossier de source : %d\n%s", w.Code, corps)
	}
	if w := servir(mux, httptest.NewRequest("GET", "/scripts/files?o=999", nil), technicien); w.Code != http.StatusNotFound {
		t.Errorf("source inconnue : %d", w.Code)
	}

	page := "/scripts/files/" + id(element)
	w = servir(mux, httptest.NewRequest("GET", page, nil), technicien)
	corps = w.Body.String()
	for _, m := range []string{"Switch d&#39;accès", "switch-acces.cfg", "Atelier", "Catalyst 2960-X", "À adapter avant envoi.", `href="` + page + `/download"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page de l'élément : %q absent", m)
		}
	}
	if !strings.Contains(corps, `<div class="crumb"><a href="/scripts">Scripts</a> / <a href="/scripts/files">Fichiers</a> / <a href="/scripts/files?o=`+id(source)+`"`) {
		t.Errorf("fil d'Ariane\n%s", corps)
	}
	if w.Code != 200 || strings.Contains(corps, page+"/copy") {
		t.Errorf("page technicien : %d, copie proposée : %v", w.Code, strings.Contains(corps, page+"/copy"))
	}
	corps = servir(mux, httptest.NewRequest("GET", page, nil), admin).Body.String()
	if !strings.Contains(corps, `action="`+page+`/copy"`) || !strings.Contains(corps, "Copier dans ma bibliothèque") || !strings.Contains(corps, ">Cisco</option>") {
		t.Errorf("copie non proposée à l'admin\n%s", corps)
	}
	w = servir(mux, httptest.NewRequest("GET", page+"/download", nil), technicien)
	if w.Code != 200 || w.Body.String() != configAcces || !strings.Contains(w.Header().Get("Content-Disposition"), "switch-acces.cfg") {
		t.Errorf("téléchargement : %d %q %q", w.Code, w.Body.String(), w.Header().Get("Content-Disposition"))
	}
}

func TestCopieFichierDansDossier(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	element := elementFichier(t, d, "Atelier", true)
	copie := "/scripts/files/" + strconv.FormatInt(element, 10) + "/copy"

	w := poster(mux, copie, url.Values{"dossier": {strconv.FormatInt(cisco, 10)}}, admin)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/library/files/") {
		t.Fatalf("copie : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(w.Header().Get("Location"), "/library/files/"), 10, 64)
	var nom, typ, compat, notes, s512 string
	var dossierID, elementID int64
	if err := d.DB.QueryRow(`SELECT nom, dossier_id, type, compatibilite, notes, sha512, IFNULL(source_element_id, 0) FROM fichiers WHERE id = ?`, id).
		Scan(&nom, &dossierID, &typ, &compat, &notes, &s512, &elementID); err != nil {
		t.Fatal(err)
	}
	h := sha512.Sum512([]byte(configAcces))
	if nom != "switch-acces.cfg" || dossierID != cisco || typ != "Configuration" || compat != "Catalyst 2960-X" ||
		notes != "À adapter avant envoi." || s512 != hex.EncodeToString(h[:]) || elementID != element {
		t.Errorf("copie : %q %d %q %q %q %d", nom, dossierID, typ, compat, notes, elementID)
	}
	if b := servir(mux, httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10), nil), technicien).Body.String(); !strings.Contains(b, "copié de Atelier") {
		t.Errorf("badge de la source absent :\n%s", b)
	}
	w = servir(mux, httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10)+"/download", nil), technicien)
	if w.Body.String() != configAcces {
		t.Errorf("contenu copié : %q", w.Body.String())
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'library.audit.copied'`, admin.ID); n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}

	// Copier deux fois crée deux fichiers, sans écraser le premier.
	if w := poster(mux, copie, url.Values{"dossier": {strconv.FormatInt(cisco, 10)}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("seconde copie : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ? AND source_element_id = ?`, cisco, element); n != 2 {
		t.Errorf("%d copies, 2 attendues", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom = 'switch-acces (2).cfg'`); n != 1 {
		t.Error("seconde copie sans nom distinct")
	}
	if w := poster(mux, copie, url.Values{"dossier": {"999"}}, admin); w.Code != http.StatusNotFound {
		t.Errorf("dossier inconnu : %d", w.Code)
	}
}

func TestBibliothequeSourceDesactivee(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	element := elementFichier(t, d, "Ancien dépôt", false)
	if corps := servir(mux, httptest.NewRequest("GET", "/scripts/files", nil), admin).Body.String(); strings.Contains(corps, "Ancien dépôt") {
		t.Error("source désactivée affichée")
	}
	page := "/scripts/files/" + strconv.FormatInt(element, 10)
	if w := servir(mux, httptest.NewRequest("GET", page, nil), admin); w.Code != http.StatusNotFound {
		t.Errorf("page d'un élément désactivé : %d", w.Code)
	}
	if w := poster(mux, page+"/copy", url.Values{"dossier": {strconv.FormatInt(cisco, 10)}}, admin); w.Code != http.StatusNotFound {
		t.Errorf("copie d'un élément désactivé : %d", w.Code)
	}
	if w := servir(mux, httptest.NewRequest("GET", page+"/download", nil), admin); w.Code != http.StatusNotFound {
		t.Errorf("téléchargement d'un élément désactivé : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 0 {
		t.Errorf("%d fichiers copiés", n)
	}
}

func TestCopieFichierTechnicien(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	element := elementFichier(t, d, "Atelier", true)
	w := poster(mux, "/scripts/files/"+strconv.FormatInt(element, 10)+"/copy", url.Values{"dossier": {strconv.FormatInt(cisco, 10)}}, technicien)
	if w.Code != http.StatusForbidden {
		t.Errorf("copie par un technicien : %d, 403 attendu", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 0 {
		t.Errorf("%d fichiers copiés", n)
	}
}

// TestPanneauFichier : ?sel= ouvre le panneau du fichier dans la liste du
// dossier : empreintes, téléchargement, envoi vers un boîtier, déplacement
// (admin) et lien vers sa fiche ; un id hors du dossier n'ouvre rien.
func TestPanneauFichier(t *testing.T) {
	d, mux := hub(t)
	d.DB.Exec(`INSERT INTO boitiers (id, nom, cree_le) VALUES (4, 'Relais-04', 0)`)
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	cisco := dossier(t, d, nil, "Cisco")
	autre := dossier(t, d, nil, "Autre")
	id, err := AjouterFichier(context.Background(), d, cisco, "c9200.bin", strings.NewReader("contenu"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := lireFichier(context.Background(), d, id)
	chemin := fmt.Sprintf("/library?folder=%d&sel=%d", cisco, id)
	corps := servir(mux, httptest.NewRequest("GET", chemin, nil), admin).Body.String()
	for _, attendu := range []string{`<aside class="drawer open"`, f.SHA512, f.MD5, fmt.Sprintf(`action="/library/files/%d/send"`, id),
		`<option value="4">Relais-04</option>`, fmt.Sprintf(`href="/library/files/%d/download"`, id), fmt.Sprintf(`action="/library/files/%d/move"`, id),
		fmt.Sprintf(`href="/library/files/%d"`, id), fmt.Sprintf(`data-sel="%d"`, id), `class="sel"`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("panneau sans %q", attendu)
		}
	}
	corps = servir(mux, httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d&sel=%d", autre, id), nil), admin).Body.String()
	if strings.Contains(corps, "drawer open") {
		t.Error("panneau d'un fichier hors du dossier")
	}
	if strings.Contains(servir(mux, httptest.NewRequest("GET", chemin, nil), technicien).Body.String(), "/move\"") {
		t.Error("déplacement proposé au technicien")
	}
}

// TestEspaceDisque : la jauge s'appelle « Espace disque » ; aucun dossier
// de site dans l'arbre de la bibliothèque.
func TestEspaceDisque(t *testing.T) {
	d, mux := hub(t)
	d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0)`)
	racine, err := RacineSite(context.Background(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	sous := dossier(t, d, &racine, "Configs")
	corps := servir(mux, apptest.EnLangue(httptest.NewRequest("GET", "/library", nil), "fr"), admin).Body.String()
	if !strings.Contains(corps, "Espace disque") || strings.Contains(corps, "Stockage du hub") {
		t.Error("jauge mal nommée")
	}
	if strings.Contains(corps, "Clinique Nord") || strings.Contains(corps, "Configs") {
		t.Error("dossier de site dans la bibliothèque")
	}
	_ = sous
}

// TestLibellesDesTypes : chaque type proposé a son libellé traduit.
func TestLibellesDesTypes(t *testing.T) {
	for _, c := range choixTypes() {
		if !i18n.Connue(c.Cle) {
			t.Errorf("type %q : clé %q inconnue", c.Valeur, c.Cle)
		}
	}
}

// TestRechercheDansLeDossier : ?q= ne garde que les fichiers du dossier
// dont le nom contient le texte (casse ignorée) ; le champ le reprend.
func TestRechercheDansLeDossier(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	for _, nom := range []string{"c9200-universalk9.bin", "ir1101-rommon.pkg"} {
		if _, err := AjouterFichier(context.Background(), d, cisco, nom, strings.NewReader("x"), admin.ID); err != nil {
			t.Fatal(err)
		}
	}
	corps := servir(mux, httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d&q=C92", cisco), nil), admin).Body.String()
	if !strings.Contains(corps, "c9200-universalk9.bin") || strings.Contains(corps, "ir1101-rommon.pkg") {
		t.Error("filtre par nom non appliqué")
	}
	if !strings.Contains(corps, `type="search" name="q" value="C92"`) || !strings.Contains(corps, fmt.Sprintf(`<input type="hidden" name="folder" value="%d">`, cisco)) {
		t.Error("champ de recherche absent ou non repris")
	}
}

// TestTelechargementAffiche : ?view=1 montre une image dans le navigateur ;
// un autre fichier, ou une image sans ?view, reste une pièce jointe.
func TestTelechargementAffiche(t *testing.T) {
	d, mux := hub(t)
	plans := dossier(t, d, nil, "Plans")
	for _, nom := range []string{"etage.PNG", "schema.svg"} {
		if w := servir(mux, requeteEnvoi(t, plans, nom, []byte("x")), admin); w.Code != http.StatusSeeOther {
			t.Fatalf("envoi de %s : %d", nom, w.Code)
		}
	}
	for _, c := range []struct{ nom, suffixe, genre, disposition string }{
		{"etage.PNG", "?view=1", "image/png", "inline"},
		{"etage.PNG", "", "application/octet-stream", "attachment"},
		{"schema.svg", "?view=1", "application/octet-stream", "attachment"},
	} {
		var id int64
		if err := d.DB.QueryRow(`SELECT id FROM fichiers WHERE nom = ?`, c.nom).Scan(&id); err != nil {
			t.Fatal(err)
		}
		w := servir(mux, httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10)+"/download"+c.suffixe, nil), technicien)
		if g, disp := w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition"); w.Code != 200 || g != c.genre || !strings.HasPrefix(disp, c.disposition) {
			t.Errorf("%s%s : %d %q %q", c.nom, c.suffixe, w.Code, g, disp)
		}
	}
}
