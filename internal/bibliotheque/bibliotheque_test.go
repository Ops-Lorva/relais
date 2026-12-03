package bibliotheque

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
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
)

var (
	admin      = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	technicien = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", TousSites: true}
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
	for _, attendu := range []string{"Cisco", "Catalyst 9200", "cat9k.bin", "SHA-512 ✓", "Nouveau dossier", "Envoyer un fichier", "Stockage du hub", "utilisés sur"} {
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
		"en": {"Library", "New folder", "Upload a file", "System image"},
		"es": {"Biblioteca", "Nueva carpeta", "Subir un archivo", "Imagen de sistema"},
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
	lea := &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Sites: []int64{1}}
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
