package bibliotheque

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func id(n int64) string { return strconv.FormatInt(n, 10) }

func TestDeplacerFichier(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	outils := dossier(t, d, nil, "Outils")
	f, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("contenu"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	w := poster(mux, "/library/move", url.Values{"fichier": {id(f)}, "vers": {id(outils)}, "retour": {id(cisco)}}, admin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/library?folder="+id(cisco) {
		t.Fatalf("déplacement : %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND dossier_id = ?`, f, outils); n != 1 {
		t.Error("fichier non déplacé")
	}
	// The content follows: the encrypted path does not depend on the folder.
	w = servir(mux, httptest.NewRequest("GET", "/library/files/"+id(f)+"/download", nil), admin)
	if w.Code != 200 || w.Body.String() != "contenu" {
		t.Errorf("téléchargement : %d %q", w.Code, w.Body.String())
	}

	// A folder dragged onto the root moves up there; without a return, we go
	// to the destination.
	sous := dossier(t, d, &cisco, "Catalyst")
	w = poster(mux, "/library/move", url.Values{"dossier": {id(sous)}, "vers": {""}}, admin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/library" {
		t.Fatalf("dossier vers la racine : %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id IS NULL`, sous); n != 1 {
		t.Error("dossier non déplacé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'library.audit.folder_moved'`); n != 1 {
		t.Errorf("%d entrées au journal", n)
	}

	// A file does not go to the root; neither file nor folder: refused.
	for _, v := range []url.Values{
		{"fichier": {id(f)}, "vers": {""}},
		{"vers": {id(cisco)}},
		{"fichier": {id(f)}, "dossier": {id(sous)}, "vers": {id(cisco)}},
		{"fichier": {"999"}, "vers": {id(cisco)}},
		{"dossier": {id(sous)}, "vers": {"999"}},
	} {
		if w := poster(mux, "/library/move", v, admin); w.Code < 400 {
			t.Errorf("%v : %d", v, w.Code)
		}
	}
}

func TestDossierDansDescendantRefuse(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	cat := dossier(t, d, &cisco, "Catalyst 9200")
	lite := dossier(t, d, &cat, "Lite")
	for _, cible := range []int64{cisco, cat, lite} {
		w := poster(mux, "/library/move", url.Values{"dossier": {id(cisco)}, "vers": {id(cible)}, "retour": {id(cisco)}}, admin)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Déplacement impossible") {
			t.Errorf("vers %d : %d", cible, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id IS NULL`, cisco); n != 1 {
		t.Error("dossier déplacé malgré le refus")
	}
}

func TestNomPrisRefuse(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	outils := dossier(t, d, nil, "Outils")
	ctx := context.Background()
	f, err := AjouterFichier(ctx, d, cisco, "a.bin", strings.NewReader("un"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AjouterFichier(ctx, d, outils, "a.bin", strings.NewReader("deux"), admin.ID); err != nil {
		t.Fatal(err)
	}
	w := poster(mux, "/library/move", url.Values{"fichier": {id(f)}, "vers": {id(outils)}, "retour": {id(cisco)}}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Errorf("fichier : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND dossier_id = ?`, f, cisco); n != 1 {
		t.Error("fichier déplacé malgré le refus")
	}

	ios := dossier(t, d, &cisco, "IOS")
	dossier(t, d, &outils, "IOS")
	w = poster(mux, "/library/move", url.Values{"dossier": {id(ios)}, "vers": {id(outils)}}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Errorf("dossier : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id = ?`, ios, cisco); n != 1 {
		t.Error("dossier déplacé malgré le refus")
	}
}

// TestEnvoiMultiple: several files through the same streamed upload; a
// name already taken is refused without overwriting the existing one.
func TestEnvoiMultiple(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	envoi := func(fichiers map[string]string, ordre ...string) *httptest.ResponseRecorder {
		var corps bytes.Buffer
		mw := multipart.NewWriter(&corps)
		mw.WriteField("dossier", id(cisco))
		mw.WriteField("type", "")
		for _, nom := range ordre {
			fw, err := mw.CreateFormFile("fichier", nom)
			if err != nil {
				t.Fatal(err)
			}
			io.WriteString(fw, fichiers[nom])
		}
		mw.Close()
		r := httptest.NewRequest("POST", "/library/files", &corps)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		return servir(mux, r, admin)
	}
	w := envoi(map[string]string{"a.bin": "un", "b.txt": "deux"}, "a.bin", "b.txt")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ? AND nom IN ('a.bin', 'b.txt')`, cisco); n != 2 {
		t.Errorf("%d fichiers", n)
	}
	w = envoi(map[string]string{"c.bin": "trois", "a.bin": "autre"}, "c.bin", "a.bin")
	if w.Code != http.StatusConflict {
		t.Errorf("doublon : %d", w.Code)
	}
	var taille int64
	if err := d.DB.QueryRow(`SELECT taille FROM fichiers WHERE dossier_id = ? AND nom = 'a.bin'`, cisco).Scan(&taille); err != nil || taille != 2 {
		t.Errorf("a.bin écrasé : %d %v", taille, err)
	}

	// The page offers multiple upload, drop and per-file tracking.
	corps := servir(mux, httptest.NewRequest("GET", "/library?folder="+id(cisco), nil), admin).Body.String()
	for _, m := range []string{`name="fichier" multiple`, "data-depot", "data-avancement", "Envoi de {0}"} {
		if !strings.Contains(corps, m) {
			t.Errorf("page sans %q", m)
		}
	}
}

func TestTechnicien403(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	outils := dossier(t, d, nil, "Outils")
	f, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("x"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []url.Values{{"fichier": {id(f)}, "vers": {id(outils)}}, {"dossier": {id(cisco)}, "vers": {id(outils)}}} {
		if w := poster(mux, "/library/move", v, technicien); w.Code != http.StatusForbidden {
			t.Errorf("%v : %d", v, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND dossier_id = ?`, f, cisco); n != 1 {
		t.Error("fichier déplacé par une technicienne")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND parent_id IS NULL`, cisco); n != 1 {
		t.Error("dossier déplacé par une technicienne")
	}

	// Nothing to drag for her; the admin, though, can drag files and folders.
	page := "/library?folder=" + id(cisco)
	if corps := servir(mux, httptest.NewRequest("GET", page, nil), technicien).Body.String(); strings.Contains(corps, "draggable") || strings.Contains(corps, "data-cible") {
		t.Error("glisser proposé à une technicienne")
	}
	corps := servir(mux, httptest.NewRequest("GET", page, nil), admin).Body.String()
	for _, m := range []string{`data-glisse="fichier:` + id(f) + `"`, `data-glisse="dossier:` + id(outils) + `"`, `data-cible="` + id(outils) + `"`, `data-cible=""`, `action="/library/move"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page admin sans %q", m)
		}
	}
}
