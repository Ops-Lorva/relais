package bibliotheque

import (
	"archive/tar"
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

const texteConfigIOS = `Building configuration...

Current configuration : 1234 bytes
!
version 15.2
service timestamps debug datetime msec
hostname SW-CORE-01
!
interface GigabitEthernet0/1
 description uplink
!
end
`

// archiveIOS rend le début d'une archive tar d'image IOS, dont la première
// entrée est le fichier info.
func archiveIOS(t *testing.T, premier string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: premier, Mode: 0o644, Size: 4, Format: tar.FormatUSTAR}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("info"))
	tw.Close()
	return b.Bytes()
}

func TestDetecterType(t *testing.T) {
	elf := []byte("\x7fELF\x02\x01\x01\x00")
	cas := []struct {
		nom     string
		tete    []byte
		attendu string
	}{
		{"c2960-lanbasek9-mz.150-2.SE11.bin", elf, "Image système"},
		{"C1100.BIN", nil, "Image système"},
		{"cat9k_iosxe.17.09.04a.SPA.bin", nil, "Image système"},
		{"asr1000-universalk9.17.03.04a.SPA.pkg", nil, "Image système"},
		{"c3750-ipservicesk9-tar.122-55.SE12.tar", archiveIOS(t, "info"), "Image système"},
		{"archive.tar", archiveIOS(t, "c3750-ipservicesk9-mz.122-55.SE12/"), "Image système"},
		{"sauvegarde.tar", archiveIOS(t, "photos/vacances.jpg"), "Autre"},
		{"faux.tar", []byte("pas une archive"), "Autre"},
		{"sw-core.cfg", nil, "Configuration"},
		{"routeur.conf", []byte("\x00\x01"), "Configuration"},
		{"running-config.txt", []byte(texteConfigIOS), "Configuration"},
		{"sw-core-01", []byte(texteConfigIOS), "Configuration"},
		{"notes.txt", []byte("Penser à rappeler le client.\nhostname à vérifier"), "Autre"},
		{"FLSASR1.lic", nil, "Licence"},
		{"putty.exe", []byte("MZ\x90\x00"), "Autre"},
		{"vide", nil, "Autre"},
	}
	for _, c := range cas {
		if got := detecterType(c.nom, c.tete); got != c.attendu {
			t.Errorf("%s : %q, attendu %q", c.nom, got, c.attendu)
		}
	}
}

// requeteSansType écrit un envoi tel que le navigateur le fait quand le
// type est laissé sur « automatique ».
func requeteSansType(t *testing.T, dossierID int64, nom string, contenu []byte) *http.Request {
	t.Helper()
	var corps bytes.Buffer
	mw := multipart.NewWriter(&corps)
	mw.WriteField("dossier", strconv.FormatInt(dossierID, 10))
	mw.WriteField("type", "")
	fw, err := mw.CreateFormFile("fichier", nom)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(contenu)
	mw.Close()
	r := httptest.NewRequest("POST", "/library/files", &corps)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func TestEnvoiTypeDetecte(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	for _, c := range []struct{ nom, contenu, attendu string }{
		{"sw-core.txt", texteConfigIOS, "Configuration"},
		{"c1100.bin", "\x7fELF", "Image système"},
		{"FLSASR1.lic", "licence", "Licence"},
		{"lisez-moi.md", "# Lisez-moi", "Autre"},
		{"gros.txt", strings.Repeat("x", 3<<20) + texteConfigIOS, "Autre"},
	} {
		if w := servir(mux, requeteSansType(t, cisco, c.nom, []byte(c.contenu)), admin); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d %s", c.nom, w.Code, w.Body.String())
		}
		var typ string
		var taille int
		if err := d.DB.QueryRow(`SELECT type, taille FROM fichiers WHERE nom = ?`, c.nom).Scan(&typ, &taille); err != nil {
			t.Fatal(err)
		}
		if typ != c.attendu || taille != len(c.contenu) {
			t.Errorf("%s : type %q taille %d, attendu %q %d", c.nom, typ, taille, c.attendu, len(c.contenu))
		}
	}
	// Un type choisi l'emporte sur la détection.
	if w := servir(mux, requeteEnvoi(t, cisco, "outil.cfg", []byte("x")), admin); w.Code != http.StatusSeeOther {
		t.Fatalf("type choisi : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom = 'outil.cfg' AND type = 'Image système'`); n != 1 {
		t.Error("le type choisi n'a pas été gardé")
	}
}

func TestSupprimerDossierVide(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	vide := dossier(t, d, &cisco, "Vide")
	w := poster(mux, "/library/folders/"+strconv.FormatInt(vide, 10)+"/delete", nil, admin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/library?folder="+strconv.FormatInt(cisco, 10) {
		t.Fatalf("suppression : %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ?`, vide); n != 0 {
		t.Error("dossier toujours là")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'library.audit.folder_deleted' AND detail = 'Vide'`, admin.ID); n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	// À la racine, retour à la racine.
	w = poster(mux, "/library/folders/"+strconv.FormatInt(cisco, 10)+"/delete", nil, admin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/library" {
		t.Fatalf("suppression racine : %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := poster(mux, "/library/folders/999/delete", nil, admin); w.Code != http.StatusNotFound {
		t.Errorf("dossier inconnu : %d", w.Code)
	}
}

func TestSupprimerDossierNonVide(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	dossier(t, d, &cisco, "Catalyst")
	for _, nom := range []string{"a.bin", "b.bin"} {
		if _, err := AjouterFichier(context.Background(), d, cisco, nom, strings.NewReader("x"), admin.ID); err != nil {
			t.Fatal(err)
		}
	}
	w := poster(mux, "/library/folders/"+strconv.FormatInt(cisco, 10)+"/delete", nil, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Dossier non vide : 2 fichiers, 1 sous-dossier") {
		t.Errorf("suppression refusée : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers`); n != 2 {
		t.Errorf("%d dossiers", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 2 {
		t.Errorf("%d fichiers", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'library.audit.folder_deleted'`); n != 0 {
		t.Errorf("journal : %d ligne(s)", n)
	}
}

func TestSupprimerDossierTechnicien(t *testing.T) {
	d, mux := hub(t)
	vide := dossier(t, d, nil, "Vide")
	if w := poster(mux, "/library/folders/"+strconv.FormatInt(vide, 10)+"/delete", nil, technicien); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers`); n != 1 {
		t.Error("dossier supprimé par un technicien")
	}
}

// TestPageDossierSobre : un bouton d'ajout, un menu du dossier, un
// stockage discret ; aucun champ sans libellé.
func TestPageDossierSobre(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	w := servir(mux, httptest.NewRequest("GET", "/library?folder="+strconv.FormatInt(cisco, 10), nil), admin)
	corps := w.Body.String()
	for _, attendu := range []string{"Ajouter un fichier", `action="/library/folders/` + strconv.FormatInt(cisco, 10) + `/delete"`,
		`<summary`, "Nouveau dossier", "/static/js/bibliotheque.js", "Licence"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	for _, absent := range []string{`name="compatibilite"`, "<h4>Stockage du hub</h4>", "aria-label=\"Nom du dossier\""} {
		if strings.Contains(corps, absent) {
			t.Errorf("page avec %q", absent)
		}
	}
	// Le technicien ne voit ni ajout ni menu.
	w = servir(mux, httptest.NewRequest("GET", "/library?folder="+strconv.FormatInt(cisco, 10), nil), technicien)
	if c := w.Body.String(); strings.Contains(c, "Ajouter un fichier") || strings.Contains(c, "/delete") {
		t.Error("actions visibles pour le technicien")
	}
}

// TestFicheTypeFacultatif : la fiche propose « aucun type » ; un fichier
// sans type n'est pas présenté comme une image système.
func TestFicheTypeFacultatif(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	id, err := AjouterFichier(context.Background(), d, cisco, "a.bin", strings.NewReader("x"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := "/library/files/" + strconv.FormatInt(id, 10)
	corps := servir(mux, httptest.NewRequest("GET", f, nil), admin).Body.String()
	if !strings.Contains(corps, `<option value="" selected>`) {
		t.Error("pas d'option « aucun type » choisie")
	}
	if w := poster(mux, f, map[string][]string{"type": {"Licence"}}, admin); w.Code != http.StatusSeeOther {
		t.Errorf("type Licence : %d", w.Code)
	}
}

func TestJournalRenommerDeplacerDossier(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	ubnt := dossier(t, d, nil, "Ubnt")
	c := "/library/folders/" + strconv.FormatInt(ubnt, 10)
	if w := poster(mux, c+"/rename", url.Values{"nom": {"Ubiquiti"}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("renommage : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'library.audit.folder_renamed' AND detail = 'Ubnt → Ubiquiti'`, admin.ID); n != 1 {
		t.Errorf("journal du renommage : %d ligne(s)", n)
	}
	if w := poster(mux, c+"/move", url.Values{"parent": {strconv.FormatInt(cisco, 10)}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("déplacement : %d", w.Code)
	}
	if w := poster(mux, c+"/move", url.Values{"parent": {""}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("déplacement à la racine : %d", w.Code)
	}
	for _, detail := range []string{"Ubiquiti → Cisco", "Ubiquiti → /"} {
		if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'library.audit.folder_moved' AND detail = ?`, admin.ID, detail); n != 1 {
			t.Errorf("journal du déplacement %q : %d ligne(s)", detail, n)
		}
	}
	// Un échec ne se journalise pas.
	poster(mux, c+"/rename", url.Values{"nom": {"Cisco"}}, admin)
	poster(mux, c+"/move", url.Values{"parent": {strconv.FormatInt(ubnt, 10)}}, admin)
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action IN ('library.audit.folder_renamed', 'library.audit.folder_moved')`); n != 3 {
		t.Errorf("journal après échecs : %d ligne(s)", n)
	}
}
