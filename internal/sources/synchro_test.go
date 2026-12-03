package sources

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestMain détourne l'API GitHub vers une adresse locale fermée : aucun
// test n'atteint le vrai GitHub, même par oubli d'un faux serveur.
func TestMain(m *testing.M) {
	apiGitHub = "https://127.0.0.1:1"
	hotesGitHub = []string{"127.0.0.1:1"}
	os.Exit(m.Run())
}

// fauxGitHub imite l'API GitHub : révision courante d'une branche, puis
// archive par redirection vers codeload (ici, un second serveur au besoin).
type fauxGitHub struct {
	api, codeload *httptest.Server

	mu        sync.Mutex
	revision  string
	archive   []byte
	vide      bool                // dépôt sans commit : 409 sur commits/{ref}
	revisions int                 // appels à commits/{ref}
	archives  int                 // téléchargements de l'archive
	jetons    map[string][]string // chemin → en-têtes Authorization reçus
}

// nouveauFauxGitHub démarre le faux GitHub ; separe met codeload sur un
// autre hôte que l'API.
func nouveauFauxGitHub(t *testing.T, separe bool) *fauxGitHub {
	t.Helper()
	g := &fauxGitHub{jetons: map[string][]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{o}/{r}/commits/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		if r.Header.Get("Accept") != "application/vnd.github.sha" {
			http.Error(w, "accept", http.StatusBadRequest)
			return
		}
		if r.PathValue("o")+"/"+r.PathValue("r") != "Ops-Lorva/relais-library" {
			http.NotFound(w, r)
			return
		}
		g.mu.Lock()
		g.revisions++
		rev, vide := g.revision, g.vide
		g.mu.Unlock()
		if vide {
			// Corps renvoyé par GitHub pour un dépôt sans commit.
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"message":"Git Repository is empty.","documentation_url":"https://docs.github.com/rest/commits/commits#get-a-commit","status":"409"}`)
			return
		}
		io.WriteString(w, rev)
	})
	mux.HandleFunc("GET /repos/{o}/{r}/tarball/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		base := g.api.URL
		if g.codeload != nil {
			base = g.codeload.URL
		}
		http.Redirect(w, r, base+"/Ops-Lorva/relais-library/legacy.tar.gz/"+r.PathValue("ref"), http.StatusFound)
	})
	telecharger := func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		g.mu.Lock()
		g.archives++
		a := g.archive
		g.mu.Unlock()
		w.Write(a)
	}
	mux.HandleFunc("GET /Ops-Lorva/relais-library/legacy.tar.gz/{ref}", telecharger)
	g.api = httptest.NewTLSServer(mux)
	t.Cleanup(g.api.Close)
	if separe {
		g.codeload = httptest.NewTLSServer(mux)
		t.Cleanup(g.codeload.Close)
	}
	ancienAPI, ancienHotes, ancienRacines := apiGitHub, hotesGitHub, racinesTLS
	t.Cleanup(func() { apiGitHub, hotesGitHub, racinesTLS = ancienAPI, ancienHotes, ancienRacines })
	apiGitHub = g.api.URL
	hotesGitHub = []string{strings.TrimPrefix(g.api.URL, "https://")}
	racinesTLS = x509.NewCertPool()
	racinesTLS.AddCert(g.api.Certificate())
	return g
}

func (g *fauxGitHub) noter(r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.jetons[r.URL.Path] = append(g.jetons[r.URL.Path], r.Header.Get("Authorization"))
}

func (g *fauxGitHub) publier(rev string, archive []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revision, g.archive, g.vide = rev, archive, false
}

// vider rend le dépôt vide : plus aucun commit.
func (g *fauxGitHub) vider() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.vide = true
}

// officielle rend l'id de la source officielle, insérée par la migration.
func officielle(t *testing.T, d *app.Deps) int64 {
	t.Helper()
	var id int64
	if err := d.DB.QueryRow(`SELECT id FROM sources WHERE officielle = 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// presents rend, par chemin, les éléments non disparus de la source.
func presents(t *testing.T, d *app.Deps, source int64) map[string]Element {
	t.Helper()
	tous, err := Elements(context.Background(), d, "")
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]Element{}
	for _, e := range tous {
		if e.SourceID == source {
			m[e.Chemin] = e
		}
	}
	return m
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSynchroniserOfficielle(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "Ops-Lorva-relais-library-aaaa111"))
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	els := presents(t, d, id)
	if len(els) != 2 {
		t.Fatalf("%d éléments : %v", len(els), els)
	}
	s := els["scripts/cisco/ios/diagnostic"]
	if s.Type != "script" || s.Dossier != "cisco/ios" || s.Source != "Relais" || s.Version != "1.0.0" {
		t.Errorf("script : %+v", s)
	}
	f := els["configs/cisco/ios/switch-acces/switch-acces.cfg"]
	if f.Type != "fichier" || f.Dossier != "cisco/ios" || f.Nom != "Switch d'accès" {
		t.Errorf("fichier : %+v", f)
	}
	src := sourceDe(t, d, id)
	if src.Revision != "aaaa1111" || src.SynchroLe == 0 || src.Erreur != "" {
		t.Errorf("source : %+v", src)
	}

	// Le fichier se rouvre en clair ; le script, en zip au format d'import.
	rc, e, err := Ouvrir(context.Background(), d, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "hostname switch-acces\n!\nend\n" || e.ID != f.ID {
		t.Errorf("fichier rouvert : %q", b)
	}
	rc, _, err = Ouvrir(context.Background(), d, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(rc)
	rc.Close()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var noms []string
	for _, f := range z.File {
		noms = append(noms, f.Name)
	}
	if strings.Join(noms, ",") != "diagnostic/relais.yaml,diagnostic/run.sh" {
		t.Errorf("zip : %v", noms)
	}
	if z.File[1].Mode().Perm()&0o100 == 0 {
		t.Error("run.sh a perdu son droit d'exécution")
	}

	// Stocké chiffré : aucun fichier de données ne contient le texte clair.
	filepath.WalkDir(filepath.Join(d.Cfg.Donnees, "sources"), func(chemin string, e os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(chemin, ".rlv") {
			brut, _ := os.ReadFile(chemin)
			if bytes.Contains(brut, []byte("hostname")) || bytes.Contains(brut, []byte("relais.yaml")) {
				t.Errorf("%s en clair", chemin)
			}
		}
		return nil
	})
}

func sourceDe(t *testing.T, d *app.Deps, id int64) Source {
	t.Helper()
	l, err := Lister(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("source %d absente", id)
	return Source{}
}

func TestRevisionInchangeeSansTelechargement(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	id := officielle(t, d)
	for range 3 {
		if err := Synchroniser(context.Background(), d, id); err != nil {
			t.Fatal(err)
		}
	}
	if g.revisions != 3 || g.archives != 1 {
		t.Errorf("%d révisions demandées, %d archives téléchargées ; 3 et 1 attendues", g.revisions, g.archives)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements`); n != 2 {
		t.Errorf("%d lignes, 2 attendues", n)
	}
}

func TestNouvelleRevision(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	avant := presents(t, d, id)

	racine := copier(t)
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/diagnostic/run.sh"), "#!/bin/sh\necho changé\n")
	os.Rename(filepath.Join(racine, "configs"), filepath.Join(t.TempDir(), "configs"))
	ecrire(t, filepath.Join(racine, "scripts/cisco/iosxe/pile/relais.yaml"), "nom: Pile\npublic: technicien\nexecutable: run.sh\n")
	ecrire(t, filepath.Join(racine, "scripts/cisco/iosxe/pile/run.sh"), "#!/bin/sh\n")
	g.publier("bbbb2222", targzDossier(t, racine, "depot"))
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}

	apres := presents(t, d, id)
	if len(apres) != 2 || apres["scripts/cisco/iosxe/pile"].ID == 0 {
		t.Fatalf("présents : %v", apres)
	}
	ancien, nouveau := avant["scripts/cisco/ios/diagnostic"], apres["scripts/cisco/ios/diagnostic"]
	if nouveau.ID == ancien.ID || nouveau.SHA512 == ancien.SHA512 {
		t.Error("script changé sans nouvelle ligne")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements`); n != 4 {
		t.Errorf("%d lignes, 4 attendues (rien n'est écrasé)", n)
	}
	cfg := avant["configs/cisco/ios/switch-acces/switch-acces.cfg"].ID
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements WHERE id = ? AND disparu_le IS NOT NULL`, cfg); n != 1 {
		t.Error("fichier disparu sans disparu_le")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements WHERE id = ? AND disparu_le IS NOT NULL`, ancien.ID); n != 1 {
		t.Error("ancienne version du script encore présente")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements WHERE id = ? AND revision = 'bbbb2222'`, nouveau.ID); n != 1 {
		t.Error("révision de la nouvelle ligne")
	}
	// L'ancienne version reste lisible.
	rc, _, err := Ouvrir(context.Background(), d, ancien.ID)
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
}

func TestJetonEnvoyeAuSeulGitHub(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, true) // codeload sur un autre hôte, non autorisé
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	admin := admin(t, d)
	id, err := Ajouter(context.Background(), d, admin, Source{Nom: "Privée", Type: "github", Depot: "Ops-Lorva/relais-library", Ref: "main"}, "jeton-tres-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	for chemin, jetons := range g.jetons {
		for _, j := range jetons {
			github := strings.HasPrefix(chemin, "/repos/")
			if github && j != "Bearer jeton-tres-secret" {
				t.Errorf("%s : %q, jeton attendu", chemin, j)
			}
			if !github && j != "" {
				t.Errorf("%s : jeton envoyé hors de GitHub (%q)", chemin, j)
			}
		}
	}
	if len(g.jetons["/Ops-Lorva/relais-library/legacy.tar.gz/aaaa1111"]) != 1 {
		t.Errorf("archive non suivie : %v", g.jetons)
	}

	// Le même hôte que l'API (codeload.github.com en vrai) reçoit le jeton.
	g2 := nouveauFauxGitHub(t, false)
	g2.publier("cccc3333", targzDossier(t, "testdata/catalogue", "depot"))
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if j := g2.jetons["/Ops-Lorva/relais-library/legacy.tar.gz/cccc3333"]; len(j) != 1 || j[0] != "Bearer jeton-tres-secret" {
		t.Errorf("codeload autorisé : %v", j)
	}
}

func TestArchiveETag(t *testing.T) {
	d := apptest.Deps(t)
	archive := targzDossier(t, "testdata/catalogue", "depot")
	var mu sync.Mutex
	etag, telechargements := `"v1"`, 0
	var entetes []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		entetes = append(entetes, r.Header.Get("PRIVATE-TOKEN"))
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		telechargements++
		w.Header().Set("ETag", etag)
		w.Write(archive)
	}))
	defer srv.Close()
	ancien := racinesTLS
	t.Cleanup(func() { racinesTLS = ancien })
	racinesTLS = x509.NewCertPool()
	racinesTLS.AddCert(srv.Certificate())

	id, err := Ajouter(context.Background(), d, admin(t, d), Source{Nom: "Forge", Type: "archive", URL: srv.URL + "/depot.tar.gz", EnteteNom: "PRIVATE-TOKEN"}, "glpat-secret")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Synchroniser(context.Background(), d, id); err != nil {
			t.Fatal(err)
		}
	}
	if telechargements != 1 {
		t.Errorf("%d téléchargements, 1 attendu", telechargements)
	}
	if s := sourceDe(t, d, id); s.Revision != `"v1"` {
		t.Errorf("révision %q", s.Revision)
	}
	for _, e := range entetes {
		if e != "glpat-secret" {
			t.Errorf("en-tête %q", e)
		}
	}
	mu.Lock()
	etag = `"v2"`
	mu.Unlock()
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if telechargements != 2 {
		t.Errorf("nouvel ETag : %d téléchargements", telechargements)
	}
}

func TestArchiveSansETag(t *testing.T) {
	d := apptest.Deps(t)
	archive := targzDossier(t, "testdata/catalogue", "depot")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	defer srv.Close()
	ancien := racinesTLS
	t.Cleanup(func() { racinesTLS = ancien })
	racinesTLS = x509.NewCertPool()
	racinesTLS.AddCert(srv.Certificate())
	id, err := Ajouter(context.Background(), d, admin(t, d), Source{Nom: "Archive", Type: "archive", URL: srv.URL + "/a.tar.gz"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Synchroniser(context.Background(), d, id); err != nil {
			t.Fatal(err)
		}
	}
	if s := sourceDe(t, d, id); len(s.Revision) != 64 {
		t.Errorf("révision %q, SHA-256 attendu", s.Revision)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements WHERE source_id = ?`, id); n != 2 {
		t.Errorf("%d lignes, 2 attendues", n)
	}
}

func TestEchecGardeLesElements(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	cas := map[string][]byte{
		"bbbb2222": targz(t, []entree{{nom: "depot/../x", contenu: []byte("x")}}),
		"cccc3333": []byte("pas une archive"),
		"dddd4444": targz(t, []entree{{nom: "depot/README.md", contenu: []byte("x")}}), // sans relais-library.yaml
	}
	for rev, a := range cas {
		g.publier(rev, a)
		if err := Synchroniser(context.Background(), d, id); err == nil {
			t.Errorf("%s : synchronisation acceptée", rev)
		}
		s := sourceDe(t, d, id)
		if s.Erreur == "" || s.Revision != "aaaa1111" {
			t.Errorf("%s : source %+v", rev, s)
		}
		if len(presents(t, d, id)) != 2 {
			t.Errorf("%s : éléments retirés", rev)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.source_sync_failed'`); n != 3 {
		t.Errorf("%d échecs journalisés", n)
	}
	// Le serveur ne répond plus : même chose.
	g.api.Close()
	if err := Synchroniser(context.Background(), d, id); err == nil || len(presents(t, d, id)) != 2 {
		t.Errorf("serveur absent : %v", err)
	}
	// Une nouvelle révision valide efface l'erreur.
	g2 := nouveauFauxGitHub(t, false)
	g2.publier("eeee5555", targzDossier(t, "testdata/catalogue", "depot"))
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if s := sourceDe(t, d, id); s.Erreur != "" || s.Revision != "eeee5555" {
		t.Errorf("source : %+v", s)
	}
}

func TestElementInvalideDansLErreur(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	racine := copier(t)
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/casse/relais.yaml"), "nom: Cassé\npublic: tous\nexecutable: run.sh\n")
	g.publier("aaaa1111", targzDossier(t, racine, "depot"))
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if len(presents(t, d, id)) != 2 {
		t.Error("les éléments valides doivent passer")
	}
	if s := sourceDe(t, d, id); !strings.Contains(s.Erreur, "scripts/cisco/ios/casse/relais.yaml") {
		t.Errorf("erreur : %q", s.Erreur)
	}
}

func TestUneSynchroParSource(t *testing.T) {
	d := apptest.Deps(t)
	id := officielle(t, d)
	if !prendre(id) {
		t.Fatal("verrou libre refusé")
	}
	if err := Synchroniser(context.Background(), d, id); !errors.Is(err, ErrEnCours) {
		t.Errorf("seconde synchronisation : %v", err)
	}
	rendre(id)
}

func TestHTTPSSeulement(t *testing.T) {
	d := apptest.Deps(t)
	if _, err := Ajouter(context.Background(), d, admin(t, d), Source{Nom: "X", Type: "archive", URL: "http://forge.example.test/a.tar.gz"}, ""); err == nil {
		t.Error("URL http acceptée")
	}
}

func TestSynchroniserDepotLocal(t *testing.T) {
	dossier := os.Getenv("RELAIS_LIBRARY_DIR")
	if dossier == "" {
		t.Skip("RELAIS_LIBRARY_DIR non défini")
	}
	archive, err := exec.Command("git", "-C", dossier, "archive", "--format=tar.gz", "--prefix=Ops-Lorva-relais-library-0000000/", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("0000000000000000000000000000000000000000", archive)
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	s := sourceDe(t, d, id)
	if s.Erreur != "" {
		t.Errorf("erreur : %s", s.Erreur)
	}
	scripts, fichiers := 0, 0
	for _, e := range presents(t, d, id) {
		if e.Type == "script" {
			scripts++
		} else {
			fichiers++
		}
	}
	t.Logf("%d scripts, %d fichiers", scripts, fichiers)
	if scripts == 0 || fichiers == 0 {
		t.Error("catalogue vide")
	}

	// La même archive, en source « archive ».
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	defer srv.Close()
	racinesTLS = x509.NewCertPool()
	racinesTLS.AddCert(srv.Certificate())
	id, err = Ajouter(context.Background(), d, nil, Source{Nom: "Locale", Type: "archive", URL: srv.URL + "/relais-library.tar.gz"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if s := sourceDe(t, d, id); s.Erreur != "" || len(presents(t, d, id)) != scripts+fichiers {
		t.Errorf("source archive : %+v", s)
	}
}

// admin crée un admin et le rend.
func admin(t *testing.T, d *app.Deps) *app.Utilisateur {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('admin@example.test', 'Léa', 'admin', 'x', ?)`, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return &app.Utilisateur{ID: id, Nom: "Léa", Role: "admin", TousSites: true}
}

func TestDemarrerSynchroniseLesSourcesEchues(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	ancienDelai, ancienPas := premierDelai, pas
	t.Cleanup(func() { premierDelai, pas = ancienDelai, ancienPas })
	premierDelai, pas = 10*time.Millisecond, 10*time.Millisecond
	// Une source désactivée n'est pas synchronisée.
	desactivee, err := Ajouter(context.Background(), d, nil, Source{Nom: "Autre", Type: "github", Depot: "Ops-Lorva/relais-library"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := Desactiver(context.Background(), d, nil, desactivee); err != nil {
		t.Fatal(err)
	}
	ctx, fin := context.WithCancel(context.Background())
	fini := demarrer(ctx, d)
	limite := time.Now().Add(5 * time.Second)
	for sourceDe(t, d, officielle(t, d)).Revision == "" && time.Now().Before(limite) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // plusieurs pas : l'intervalle n'est pas écoulé
	fin()
	<-fini
	if s := sourceDe(t, d, officielle(t, d)); s.Revision != "aaaa1111" {
		t.Fatalf("source officielle non synchronisée : %+v", s)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.revisions != 1 {
		t.Errorf("%d révisions demandées, 1 attendue", g.revisions)
	}
	if s := sourceDe(t, d, desactivee); s.SynchroLe != 0 {
		t.Error("source désactivée synchronisée")
	}
}

func TestDepotVide(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.vider()
	id := officielle(t, d)
	for range 2 {
		if err := Synchroniser(context.Background(), d, id); err != nil {
			t.Fatalf("dépôt vide : %v", err)
		}
	}
	s := sourceDe(t, d, id)
	if s.Erreur != "" || s.SynchroLe == 0 || !s.Vide() {
		t.Errorf("source : %+v", s)
	}
	if g.archives != 0 {
		t.Errorf("%d téléchargements", g.archives)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.source_sync_failed'`); n != 0 {
		t.Errorf("%d échecs journalisés", n)
	}

	// Des éléments déjà connus disparaissent quand le dépôt se vide.
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if s := sourceDe(t, d, id); s.Vide() || len(presents(t, d, id)) != 2 {
		t.Errorf("après publication : %+v", s)
	}
	g.vider()
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if s := sourceDe(t, d, id); !s.Vide() || len(presents(t, d, id)) != 0 {
		t.Errorf("après vidage : %+v, %d éléments", s, len(presents(t, d, id)))
	}

	// La page le dit.
	w := page(t, d)(admin(t, d), "GET", "/settings/sources", nil)
	if corps := w.Body.String(); !strings.Contains(corps, "dépôt vide") || !strings.Contains(corps, "0 script") {
		t.Errorf("page sans « dépôt vide »")
	}
}

func TestEchecRepeteJournaliseUneFois(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", []byte("pas une archive"))
	id := officielle(t, d)
	echecs := func() int {
		return compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.source_sync_failed'`)
	}
	for range 2 {
		if err := Synchroniser(context.Background(), d, id); err == nil {
			t.Fatal("synchronisation acceptée")
		}
	}
	if n := echecs(); n != 1 {
		t.Errorf("même échec deux fois : %d journalisés, 1 attendu", n)
	}
	// Une autre erreur se journalise.
	g.publier("bbbb2222", targz(t, []entree{{nom: "depot/README.md", contenu: []byte("x")}}))
	Synchroniser(context.Background(), d, id)
	if n := echecs(); n != 2 {
		t.Errorf("erreur changée : %d journalisés, 2 attendus", n)
	}
	// Retour à OK, puis de nouveau le même échec : nouvelle notification.
	g.publier("cccc3333", targzDossier(t, "testdata/catalogue", "depot"))
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	g.publier("bbbb2222", targz(t, []entree{{nom: "depot/README.md", contenu: []byte("x")}}))
	Synchroniser(context.Background(), d, id)
	if n := echecs(); n != 3 {
		t.Errorf("échec après retour à OK : %d journalisés, 3 attendus", n)
	}
}
