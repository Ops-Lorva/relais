package scripts

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

const manifestePoE = `nom: Reset ports PoE
description: Coupe puis rallume les ports PoE choisis.
version: 0.2.0
public: technicien
besoin: [console]
parametres:
  - id: ports
    type: choix
    source: interfaces
    libelle: Ports
    requis: true
etapes:
  - Équipement détecté
  - Ports coupés
  - Ports rallumés
executable: run.sh
`

type entree struct{ nom, contenu string }

func archive(t *testing.T, entrees ...entree) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range entrees {
		w, err := z.Create(e.nom)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, e.contenu)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func archivePoE(t *testing.T) []byte {
	return archive(t,
		entree{"Reset PoE/", ""},
		entree{"Reset PoE/relais.yaml", manifestePoE},
		entree{"Reset PoE/run.sh", "#!/bin/sh\necho ok\n"},
	)
}

func importer(t *testing.T, d *app.Deps, z []byte, parID int64) (int64, error) {
	t.Helper()
	return Importer(context.Background(), d, bytes.NewReader(z), int64(len(z)), parID)
}

func ajouterUtilisateur(t *testing.T, d *app.Deps, nom, role string) *app.Utilisateur {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES (?, ?, ?, 'x', 0)`,
		strings.ToLower(nom)+"@exemple.test", nom, role)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return &app.Utilisateur{ID: id, Nom: nom, Role: role, TousSites: true}
}

func nombreScripts(t *testing.T, d *app.Deps) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(`SELECT COUNT(*) FROM scripts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImporterZip(t *testing.T) {
	d := apptest.Deps(t)
	u := ajouterUtilisateur(t, d, "Bruno", "admin")
	z := archivePoE(t)
	id, err := importer(t, d, z, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var slug, nom, version, public, besoin, etat, chemin, manifeste string
	var par int64
	err = d.DB.QueryRow(`SELECT slug, nom, version, public, besoin, etat, chemin, manifeste, importe_par FROM scripts WHERE id = ?`, id).
		Scan(&slug, &nom, &version, &public, &besoin, &etat, &chemin, &manifeste, &par)
	if err != nil {
		t.Fatal(err)
	}
	if slug != "reset-poe" || nom != "Reset ports PoE" || version != "0.2.0" || public != "technicien" ||
		besoin != "console" || etat != "brouillon" || par != u.ID || manifeste != manifestePoE {
		t.Errorf("ligne : %q %q %q %q %q %q %d", slug, nom, version, public, besoin, etat, par)
	}
	if chemin != filepath.Join("scripts", strconv.FormatInt(id, 10)+".zip.rlv") {
		t.Errorf("chemin %q", chemin)
	}
	chiffre, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, chemin))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(chiffre, []byte("relais.yaml")) {
		t.Error("archive stockée en clair")
	}
	clair, err := d.Cles.Ouvrir(chiffre)
	if err != nil || !bytes.Equal(clair, z) {
		t.Errorf("archive déchiffrée différente (%v)", err)
	}
	var action, detail string
	d.DB.QueryRow(`SELECT action, detail FROM journal WHERE acteur_id = ?`, u.ID).Scan(&action, &detail)
	if action != "scripts.audit.imported" || detail != "Reset ports PoE 0.2.0" {
		t.Errorf("journal : %q, %q", action, detail)
	}
	entrees, _ := os.ReadDir(filepath.Join(d.Cfg.Donnees, "scripts"))
	if len(entrees) != 1 {
		t.Errorf("%d fichiers dans scripts/, 1 attendu", len(entrees))
	}
}

func TestImporterAPlat(t *testing.T) {
	d := apptest.Deps(t)
	y := strings.Replace(strings.Replace(manifestePoE, "version: 0.2.0\n", "", 1), "Reset ports PoE", "Récupérer la config", 1)
	id, err := importer(t, d, archive(t, entree{"relais.yaml", y}, entree{"run.sh", "#!/bin/sh\n"}), 0)
	if err != nil {
		t.Fatal(err)
	}
	var slug, version string
	d.DB.QueryRow(`SELECT slug, version FROM scripts WHERE id = ?`, id).Scan(&slug, &version)
	if slug != "recuperer-la-config" || version != "0.1.0" {
		t.Errorf("slug %q version %q", slug, version)
	}
}

func TestZipSlip(t *testing.T) {
	for _, nom := range []string{"../evil.sh", "/etc/evil.sh", "a/../../evil.sh", "a\\..\\evil.sh", "C:/evil.sh"} {
		t.Run(nom, func(t *testing.T) {
			d := apptest.Deps(t)
			_, err := importer(t, d, archive(t,
				entree{"relais.yaml", manifestePoE},
				entree{"run.sh", "#!/bin/sh\n"},
				entree{nom, "rm -rf /"},
			), 0)
			var ea *ErrArchive
			if !errors.As(err, &ea) || !strings.Contains(err.Error(), "chemin") {
				t.Fatalf("erreur %v, refus de chemin attendu", err)
			}
			if nombreScripts(t, d) != 0 {
				t.Error("script créé")
			}
		})
	}
}

func TestLienSymboliqueRefuse(t *testing.T) {
	d := apptest.Deps(t)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range []entree{{"relais.yaml", manifestePoE}, {"run.sh", "#!/bin/sh\n"}} {
		w, _ := z.Create(e.nom)
		io.WriteString(w, e.contenu)
	}
	h := &zip.FileHeader{Name: "lien"}
	h.SetMode(os.ModeSymlink | 0o777)
	w, _ := z.CreateHeader(h)
	io.WriteString(w, "/etc/passwd")
	z.Close()
	if _, err := importer(t, d, b.Bytes(), 0); err == nil {
		t.Fatal("lien symbolique accepté")
	}
}

func TestSansExecutable(t *testing.T) {
	d := apptest.Deps(t)
	_, err := importer(t, d, archive(t, entree{"poe/relais.yaml", manifestePoE}, entree{"poe/autre.sh", ""}), 0)
	if err == nil || !strings.Contains(err.Error(), "run.sh") {
		t.Fatalf("erreur %v, exécutable absent attendu", err)
	}
	if nombreScripts(t, d) != 0 {
		t.Error("script créé")
	}
}

func TestSansManifeste(t *testing.T) {
	d := apptest.Deps(t)
	_, err := importer(t, d, archive(t, entree{"poe/run.sh", ""}), 0)
	if err == nil || !strings.Contains(err.Error(), "relais.yaml") {
		t.Fatalf("erreur %v", err)
	}
}

func TestManifesteInvalideRefuse(t *testing.T) {
	d := apptest.Deps(t)
	y := strings.Replace(manifestePoE, "public: technicien", "public: tous", 1)
	_, err := importer(t, d, archive(t, entree{"relais.yaml", y}, entree{"run.sh", ""}), 0)
	var ea *ErrArchive
	if !errors.As(err, &ea) || !strings.Contains(err.Error(), "public") {
		t.Fatalf("erreur %v", err)
	}
}

func TestPlusieursRacines(t *testing.T) {
	d := apptest.Deps(t)
	_, err := importer(t, d, archive(t,
		entree{"a/relais.yaml", manifestePoE}, entree{"a/run.sh", ""}, entree{"b/autre", ""}), 0)
	if err == nil || !strings.Contains(err.Error(), "racine") {
		t.Fatalf("erreur %v", err)
	}
}

func TestArchiveTropGrosse(t *testing.T) {
	d := apptest.Deps(t)
	z := archivePoE(t)
	_, err := Importer(context.Background(), d, bytes.NewReader(z), TailleMaxArchive+1, 0)
	if err == nil || !strings.Contains(err.Error(), "20 Mio") {
		t.Fatalf("erreur %v", err)
	}
}

func TestTropDEntrees(t *testing.T) {
	d := apptest.Deps(t)
	e := []entree{{"relais.yaml", manifestePoE}, {"run.sh", ""}}
	for i := range maxEntrees {
		e = append(e, entree{"f" + strconv.Itoa(i), ""})
	}
	_, err := importer(t, d, archive(t, e...), 0)
	if err == nil || !strings.Contains(err.Error(), "fichiers") {
		t.Fatalf("erreur %v", err)
	}
}

func TestBombe(t *testing.T) {
	d := apptest.Deps(t)
	vieux := maxDecompresse
	maxDecompresse = 1 << 20
	t.Cleanup(func() { maxDecompresse = vieux })
	gros := strings.Repeat("0", 2<<20)

	// Taille annoncée honnête.
	_, err := importer(t, d, archive(t, entree{"relais.yaml", manifestePoE}, entree{"run.sh", gros}), 0)
	if err == nil || !strings.Contains(err.Error(), "décompress") {
		t.Fatalf("erreur %v", err)
	}

	// Taille annoncée mensongère : le contenu réel compte.
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("relais.yaml")
	io.WriteString(w, manifestePoE)
	brut := archive(t, entree{"run.sh", gros})
	source, _ := zip.NewReader(bytes.NewReader(brut), int64(len(brut)))
	h := source.File[0].FileHeader
	h.UncompressedSize64 = 10
	raw, _ := source.File[0].OpenRaw()
	rw, _ := z.CreateRaw(&h)
	io.Copy(rw, raw)
	z.Close()
	if _, err := importer(t, d, b.Bytes(), 0); err == nil {
		t.Fatal("taille mensongère acceptée")
	}
	if nombreScripts(t, d) != 0 {
		t.Error("script créé")
	}
}

// --- HTTP ---

func requeteImport(t *testing.T, z []byte, u *app.Utilisateur) *http.Request {
	t.Helper()
	var corps bytes.Buffer
	mw := multipart.NewWriter(&corps)
	fw, _ := mw.CreateFormFile("archive", "poe.zip")
	fw.Write(z)
	mw.Close()
	r := httptest.NewRequest("POST", "/scripts", &corps)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return apptest.EnLangue(apptest.ConnecterComme(r, u), "fr")
}

func servir(d *app.Deps, r *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	Register(mux, d)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestImportHTTP(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	w := servir(d, requeteImport(t, archivePoE(t), admin))
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/scripts/") {
		t.Fatalf("code %d, Location %q", w.Code, w.Header().Get("Location"))
	}
}

func TestDoubleImport(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	if _, err := importer(t, d, archivePoE(t), admin.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := importer(t, d, archivePoE(t), admin.ID); !errors.Is(err, ErrExiste) {
		t.Fatalf("erreur %v, ErrExiste attendue", err)
	}
	w := servir(d, requeteImport(t, archivePoE(t), admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("code %d, 409 attendu", w.Code)
	}
	if !strings.Contains(w.Body.String(), "existe déjà") {
		t.Error("message absent de la page")
	}
	if nombreScripts(t, d) != 1 {
		t.Error("doublon créé")
	}
}

func TestImportInvalideHTTP(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	w := servir(d, requeteImport(t, archive(t, entree{"../evil.sh", ""}), admin))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "chemin") {
		t.Fatalf("code %d", w.Code)
	}
	w = servir(d, requeteImport(t, []byte("pas un zip"), admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("code %d", w.Code)
	}
}

func TestTechnicienNImportePas(t *testing.T) {
	d := apptest.Deps(t)
	tech := ajouterUtilisateur(t, d, "Léa", "technicien")
	w := servir(d, requeteImport(t, archivePoE(t), tech))
	if w.Code != http.StatusForbidden {
		t.Fatalf("code %d, 403 attendu", w.Code)
	}
	if nombreScripts(t, d) != 0 {
		t.Error("script créé")
	}
}

func TestListeEtDetail(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	tech := ajouterUtilisateur(t, d, "Léa", "technicien")
	id, err := importer(t, d, archivePoE(t), admin.ID)
	if err != nil {
		t.Fatal(err)
	}

	w := servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/scripts", nil), tech), "fr"))
	corps := w.Body.String()
	if w.Code != 200 || !strings.Contains(corps, "Reset ports PoE") || !strings.Contains(corps, "brouillon") || !strings.Contains(corps, "0.2.0") {
		t.Fatalf("liste : %d\n%s", w.Code, corps)
	}
	if strings.Contains(corps, `name="archive"`) {
		t.Error("formulaire d'import montré à un technicien")
	}
	w = servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/scripts", nil), admin), "fr"))
	if !strings.Contains(w.Body.String(), `name="archive"`) || !strings.Contains(w.Body.String(), "Importer un dossier") {
		t.Error("formulaire d'import absent pour l'admin")
	}

	w = servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/scripts/"+strconv.FormatInt(id, 10), nil), tech), "fr"))
	corps = w.Body.String()
	if w.Code != 200 || !strings.Contains(corps, "Ports rallumés") || !strings.Contains(corps, "interfaces") && !strings.Contains(corps, "choix") {
		t.Fatalf("détail : %d\n%s", w.Code, corps)
	}
	w = servir(d, apptest.ConnecterComme(httptest.NewRequest("GET", "/scripts/999", nil), tech))
	if w.Code != http.StatusNotFound {
		t.Errorf("script inconnu : %d", w.Code)
	}
}

// TestScriptsLangues : liste, détail et messages suivent la langue de la
// requête ; l'état et le public sont traduits, pas leur valeur stockée.
func TestScriptsLangues(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	id, err := importer(t, d, archivePoE(t), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	for langue, attendus := range map[string][]string{
		"en": {"Import a folder", "draft", "technician", "This script already exists in this version", "Parameters", "Required"},
		"es": {"Importar una carpeta", "borrador", "técnico", "Este script ya existe en esta versión", "Parámetros", "Obligatorio"},
	} {
		corps := servir(d, apptest.EnLangue(requeteImport(t, archivePoE(t), admin), langue)).Body.String()
		corps += servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/scripts/"+strconv.FormatInt(id, 10), nil), admin), langue)).Body.String()
		for _, m := range attendus {
			if !strings.Contains(corps, m) {
				t.Errorf("%s : %q absent", langue, m)
			}
		}
	}
	var action, detail string
	d.DB.QueryRow(`SELECT action, detail FROM journal WHERE acteur_id = ?`, admin.ID).Scan(&action, &detail)
	if action != "scripts.audit.imported" || detail != "Reset ports PoE 0.2.0" {
		t.Errorf("journal : %q, %q", action, detail)
	}
}
