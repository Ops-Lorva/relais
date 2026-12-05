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

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/publication"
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

// TestSlugTropLong : un identifiant de plus de 64 caractères, que les
// boîtiers refuseraient, est refusé dès l'import ; 64 passe.
func TestSlugTropLong(t *testing.T) {
	d := apptest.Deps(t)
	long := strings.Repeat("a", 65)
	_, err := importer(t, d, archive(t, entree{long + "/relais.yaml", manifestePoE}, entree{long + "/run.sh", "#!/bin/sh\n"}), 0)
	var refus *ErrArchive
	if !errors.As(err, &refus) || !strings.Contains(err.Error(), "64") {
		t.Fatalf("erreur %v, refus attendu", err)
	}
	if nombreScripts(t, d) != 0 {
		t.Error("script créé")
	}
	juste := strings.Repeat("b", 64)
	if _, err := importer(t, d, archive(t, entree{juste + "/relais.yaml", manifestePoE}, entree{juste + "/run.sh", "#!/bin/sh\n"}), 0); err != nil {
		t.Fatalf("64 caractères : %v", err)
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

// TestExecutableParDefaut : sans « executable », run.sh s'il est dans
// l'archive ; sinon l'archive est refusée en le nommant.
func TestExecutableParDefaut(t *testing.T) {
	d := apptest.Deps(t)
	sans := strings.Replace(manifestePoE, "executable: run.sh\n", "", 1)
	if _, err := importer(t, d, archive(t, entree{"poe/relais.yaml", sans}, entree{"poe/run.sh", "#!/bin/sh\n"}), 0); err != nil {
		t.Fatalf("archive avec run.sh refusée : %v", err)
	}
	_, err := importer(t, d, archive(t, entree{"autre/relais.yaml", sans}, entree{"autre/go.sh", ""}), 0)
	if err == nil || !strings.Contains(err.Error(), "run.sh") {
		t.Fatalf("erreur %v, run.sh absent attendu", err)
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
	// Paramètres : le tableau tient dans sa carte, les libellés passent à
	// la ligne (relais.css, table.t.souple).
	if !strings.Contains(corps, `<table class="t souple">`) {
		t.Error("tableau des paramètres sans retour à la ligne")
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

// --- Sources ---

const manifesteDiagnostic = `nom: Diagnostic
description: Relevé en lecture seule.
version: 1.0.0
public: technicien
besoin: [equipement]
etapes:
  - Relevé
executable: run.sh
compatibilite: [IOS 15.2, IOS-XE]
notes: Aucune modification.
`

// source déclare une source de test, active ou non.
func source(t *testing.T, d *app.Deps, nom string, active bool) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO sources (nom, type, url, active, revision) VALUES (?, 'archive', 'https://depot.example.test/c.tar.gz', ?, 'r1')`,
		nom, active)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// elementScript ajoute à la source un script lu au chemin donné, avec ses
// données chiffrées comme après une synchronisation.
func elementScript(t *testing.T, d *app.Deps, sourceID int64, chemin, manifeste string, z []byte) int64 {
	t.Helper()
	m, err := LireManifeste([]byte(manifeste))
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.DB.Exec(`INSERT INTO source_elements (source_id, type, chemin, nom, version, manifeste, taille, revision)
		VALUES (?, 'script', ?, ?, ?, ?, ?, 'abc123')`, sourceID, chemin, m.Nom, m.Version, manifeste, len(z))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	donnees := filepath.Join("sources", strconv.FormatInt(sourceID, 10), strconv.FormatInt(id, 10)+".rlv")
	if err := ecrireChiffre(d, donnees, bytes.NewReader(z)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE source_elements SET donnees = ? WHERE id = ?`, filepath.ToSlash(donnees), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func archiveDiagnostic(t *testing.T, version string) []byte {
	return archive(t,
		entree{"diagnostic/relais.yaml", strings.Replace(manifesteDiagnostic, "1.0.0", version, 1)},
		entree{"diagnostic/run.sh", "#!/bin/sh\necho ok\n"},
	)
}

// catalogue rend des dépendances avec Bruno (admin), Léa (technicienne),
// un script importé, une source active et une source désactivée qui
// portent chacune un script.
func catalogue(t *testing.T) (d *app.Deps, admin, tech *app.Utilisateur, element, cache int64) {
	t.Helper()
	d = apptest.Deps(t)
	admin = ajouterUtilisateur(t, d, "Bruno", "admin")
	tech = ajouterUtilisateur(t, d, "Léa", "technicien")
	if _, err := importer(t, d, archivePoE(t), admin.ID); err != nil {
		t.Fatal(err)
	}
	element = elementScript(t, d, source(t, d, "Atelier", true), "scripts/cisco/ios/diagnostic", manifesteDiagnostic, archiveDiagnostic(t, "1.0.0"))
	cache = elementScript(t, d, source(t, d, "Ancien dépôt", false), "scripts/juniper/inventaire",
		strings.Replace(manifesteDiagnostic, "Diagnostic", "Inventaire Junos", 1), archiveDiagnostic(t, "1.0.0"))
	return
}

func obtenir(d *app.Deps, chemin string, u *app.Utilisateur) *httptest.ResponseRecorder {
	return servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", chemin, nil), u), "fr"))
}

func poster(d *app.Deps, chemin string, u *app.Utilisateur) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, nil)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return servir(d, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
}

func TestCatalogueAvecSources(t *testing.T) {
	d, admin, tech, element, _ := catalogue(t)
	w := obtenir(d, "/scripts", tech)
	corps := w.Body.String()
	if w.Code != 200 || !strings.Contains(corps, "Mes scripts") || !strings.Contains(corps, "Reset ports PoE") {
		t.Fatalf("liste : %d\n%s", w.Code, corps)
	}
	lien := `href="/scripts/sources/` + strconv.FormatInt(element, 10) + `"`
	if v := visibles(corps); len(v) != 2 || v[0] != "Diagnostic" || !strings.Contains(corps, lien) || !strings.Contains(corps, "Atelier › cisco/ios") {
		t.Errorf("script de la source absent : %q\n%s", v, corps)
	}

	chemin := "/scripts/sources/" + strconv.FormatInt(element, 10)
	w = obtenir(d, chemin, tech)
	corps = w.Body.String()
	for _, m := range []string{"Diagnostic", "1.0.0", "abc123", "Atelier", "IOS 15.2, IOS-XE", "Aucune modification.", "Relevé"} {
		if !strings.Contains(corps, m) {
			t.Errorf("détail : %q absent", m)
		}
	}
	if w.Code != 200 || strings.Contains(corps, chemin+"/copy") {
		t.Errorf("détail technicien : %d, copie proposée : %v", w.Code, strings.Contains(corps, chemin+"/copy"))
	}
	corps = obtenir(d, chemin, admin).Body.String()
	if !strings.Contains(corps, `action="`+chemin+`/copy"`) || !strings.Contains(corps, "Copier dans mes scripts") {
		t.Error("copie non proposée à l'admin")
	}
	if w := obtenir(d, "/scripts/sources/999", tech); w.Code != http.StatusNotFound {
		t.Errorf("élément inconnu : %d", w.Code)
	}
}

func TestSourceDesactiveeMasquee(t *testing.T) {
	d, admin, _, _, cache := catalogue(t)
	corps := obtenir(d, "/scripts", admin).Body.String()
	if strings.Contains(corps, "Ancien dépôt") || strings.Contains(corps, "Inventaire Junos") {
		t.Error("source désactivée affichée")
	}
	chemin := "/scripts/sources/" + strconv.FormatInt(cache, 10)
	if w := obtenir(d, chemin, admin); w.Code != http.StatusNotFound {
		t.Errorf("détail d'une source désactivée : %d", w.Code)
	}
	if w := poster(d, chemin+"/copy", admin); w.Code != http.StatusNotFound {
		t.Errorf("copie d'une source désactivée : %d", w.Code)
	}
	if n := nombreScripts(t, d); n != 1 {
		t.Errorf("%d scripts, 1 attendu", n)
	}
}

func TestCopieScriptModifiable(t *testing.T) {
	d, admin, tech, element, _ := catalogue(t)
	w := poster(d, "/scripts/sources/"+strconv.FormatInt(element, 10)+"/copy", admin)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/scripts/") {
		t.Fatalf("copie : %d %q", w.Code, w.Header().Get("Location"))
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(w.Header().Get("Location"), "/scripts/"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	var slug, version, origine, dossier, etat string
	var elementID int64
	if err := d.DB.QueryRow(`SELECT slug, version, origine, dossier, IFNULL(source_element_id, 0), etat FROM scripts WHERE id = ?`, id).
		Scan(&slug, &version, &origine, &dossier, &elementID, &etat); err != nil {
		t.Fatal(err)
	}
	if slug != "diagnostic" || version != "1.0.0" || origine != "source" || dossier != "cisco/ios" || elementID != element || etat != "brouillon" {
		t.Errorf("copie : %q %q %q %q %d %q", slug, version, origine, dossier, elementID, etat)
	}
	var action, detail string
	d.DB.QueryRow(`SELECT action, detail FROM journal WHERE acteur_id = ? ORDER BY id DESC`, admin.ID).Scan(&action, &detail)
	if action != "scripts.audit.copied" || !strings.Contains(detail, "Diagnostic 1.0.0") || !strings.Contains(detail, "Atelier") {
		t.Errorf("journal : %q, %q", action, detail)
	}

	// Une nouvelle version importée par-dessus la copie : les deux lignes restent.
	if _, err := importer(t, d, archiveDiagnostic(t, "1.1.0"), admin.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM scripts WHERE slug = 'diagnostic'`).Scan(&n)
	if n != 2 {
		t.Errorf("%d versions de diagnostic, 2 attendues", n)
	}
	// Copier encore la même version n'écrase rien.
	if w := poster(d, "/scripts/sources/"+strconv.FormatInt(element, 10)+"/copy", admin); w.Code != http.StatusConflict {
		t.Errorf("seconde copie : %d, 409 attendu", w.Code)
	}

	corps := obtenir(d, "/scripts?o=mine", tech).Body.String()
	if !strings.Contains(corps, "copié de Atelier") || !strings.Contains(corps, "Mes scripts › cisco/ios") {
		t.Errorf("badge de copie ou dossier absent de « Mes scripts »\n%s", corps)
	}
	if !strings.Contains(obtenir(d, "/scripts/"+strconv.FormatInt(id, 10), tech).Body.String(), "copié de Atelier") {
		t.Error("badge de copie absent du détail")
	}
}

func TestCopieTechnicien(t *testing.T) {
	d, _, tech, element, _ := catalogue(t)
	if w := poster(d, "/scripts/sources/"+strconv.FormatInt(element, 10)+"/copy", tech); w.Code != http.StatusForbidden {
		t.Errorf("copie par un technicien : %d, 403 attendu", w.Code)
	}
	if n := nombreScripts(t, d); n != 1 {
		t.Errorf("%d scripts, 1 attendu", n)
	}
}

func TestRetirerScript(t *testing.T) {
	d, admin, tech, _, _ := catalogue(t)
	var id int64
	d.DB.QueryRow(`SELECT id FROM scripts`).Scan(&id)
	chemin := "/scripts/" + strconv.FormatInt(id, 10) + "/retire"
	if !strings.Contains(obtenir(d, "/scripts/"+strconv.FormatInt(id, 10), admin).Body.String(), `action="`+chemin+`"`) {
		t.Error("retrait non proposé à l'admin")
	}
	if w := poster(d, chemin, tech); w.Code != http.StatusForbidden {
		t.Errorf("retrait par un technicien : %d", w.Code)
	}
	if w := poster(d, chemin, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : %d", w.Code)
	}
	var retire int64
	d.DB.QueryRow(`SELECT IFNULL(retire_le, 0) FROM scripts WHERE id = ?`, id).Scan(&retire)
	if retire == 0 || nombreScripts(t, d) != 1 {
		t.Fatalf("retire_le %d, %d scripts", retire, nombreScripts(t, d))
	}
	corps := obtenir(d, "/scripts?o=mine", tech).Body.String()
	if strings.Contains(corps, "Reset ports PoE") || !strings.Contains(corps, `href="/scripts?o=mine&amp;retired=1"`) {
		t.Error("script retiré affiché par défaut, ou lien des retirés absent")
	}
	corps = obtenir(d, "/scripts?o=mine&retired=1", tech).Body.String()
	if v := visibles(corps); len(v) != 1 || v[0] != "Reset ports PoE" || !strings.Contains(corps, "retiré") {
		t.Error("script retiré absent de « Afficher les retirés »")
	}
	var action string
	d.DB.QueryRow(`SELECT action FROM journal WHERE acteur_id = ? ORDER BY id DESC`, admin.ID).Scan(&action)
	if action != "scripts.audit.retired" {
		t.Errorf("journal : %q", action)
	}
}

// --- Signature et publication (internal/publication) ---

// signerEtPublierEnBase pose une clé hors ligne, une signature et une
// publication vers tout le parc, comme la page de publication.
func signerEtPublierEnBase(t *testing.T, d *app.Deps, id int64) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO cles_publication (id, publique, cree_le) VALUES ('0123456789abcdef', 'AAAA', 1)`,
		`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_par, signe_le, sha256, taille)
			VALUES ('script', ?1, '0123456789abcdef', 'x', 'c2ln', 1, 1, 1, 'abcd', 10)`,
		`INSERT INTO publications (script_id, cible, publie_par, publie_le) VALUES (?1, 'tous', 1, 1)`,
		`UPDATE scripts SET etat = 'publie' WHERE id = ?1`,
	} {
		var args []any
		if strings.Contains(q, "?1") {
			args = append(args, id)
		}
		if _, err := d.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDetailPublication : la fiche d'un script dit s'il est signé et où
// il est publié ; l'admin y trouve « Signer et publier » et le retrait,
// le technicien rien de cela.
func TestDetailPublication(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	tech := ajouterUtilisateur(t, d, "Léa", "technicien")
	id, err := importer(t, d, archivePoE(t), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	chemin := "/scripts/" + strconv.FormatInt(id, 10)
	corps := obtenir(d, chemin, admin).Body.String()
	for _, m := range []string{`href="` + chemin + `/publications/new"`, "Signer et publier", `href="/settings/sources"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("admin, non signé : %q absent", m)
		}
	}
	if strings.Contains(obtenir(d, chemin, tech).Body.String(), "/publications/new") {
		t.Error("technicien : lien de publication")
	}

	signerEtPublierEnBase(t, d, id)
	corps = obtenir(d, chemin, admin).Body.String()
	for _, m := range []string{"0123456789abcdef", "Tout le parc", `action="` + chemin + `/publications/1/withdraw"`, "publié"} {
		if !strings.Contains(corps, m) {
			t.Errorf("admin, publié : %q absent", m)
		}
	}
	corps = obtenir(d, chemin, tech).Body.String()
	if !strings.Contains(corps, "Tout le parc") || strings.Contains(corps, "/withdraw") || strings.Contains(corps, "/publications/new") {
		t.Errorf("technicien, publié :\n%s", corps)
	}
	for langue, m := range map[string]string{"en": "The whole fleet", "es": "Todo el parque"} {
		if !strings.Contains(servir(d, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", chemin, nil), admin), langue)).Body.String(), m) {
			t.Errorf("%s : %q absent", langue, m)
		}
	}
}

// TestRetraitPousseListes : un script retiré du catalogue quitte aussitôt
// la liste des boîtiers en ligne.
func TestRetraitPousseListes(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	id, err := importer(t, d, archivePoE(t), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	signerEtPublierEnBase(t, d, id)
	publication.Register(http.NewServeMux(), d)
	d.DB.Exec(`INSERT INTO boitiers (id, nom, version_agent) VALUES (4, 'Relais-04', '0.5.0')`)
	agents := d.Agents.(*apptest.FauxAgents)
	agents.Connecter(4)
	derniere := func() agentproto.Scripts {
		var s agentproto.Scripts
		for _, e := range agents.Envois() {
			if e.Message.Type == agentproto.TScripts {
				e.Message.Lire(&s)
			}
		}
		return s
	}
	if s := derniere(); len(s.Liste) != 1 {
		t.Fatalf("liste initiale : %+v", s)
	}
	if w := poster(d, "/scripts/"+strconv.FormatInt(id, 10)+"/retire", admin); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : %d", w.Code)
	}
	if s := derniere(); len(s.Liste) != 0 {
		t.Errorf("liste après retrait : %+v", s)
	}
}
