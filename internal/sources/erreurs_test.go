package sources

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/i18n/i18ntest"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/scripts"
)

// TestErreursTraduites : les erreurs de synchronisation gardées en base
// (texte de l'import) s'affichent dans la langue de qui regarde ; le
// chemin qui préfixe une ligne et les lignes inconnues passent tels quels.
func TestErreursTraduites(t *testing.T) {
	m, err := manifeste.Lire([]byte("nom: Stockage\npublic: technicien\nexecutable: run.sh\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n"))
	if err != nil {
		t.Fatal(err)
	}
	retire := m.RolesRetires()
	if retire == nil {
		t.Fatal("rôle retiré accepté")
	}
	texte := texteRefus(append(fautes("scripts/cisco/ios/stockage/relais.yaml", retire), fautes("scripts/x/relais.yaml", errors.New("nom : absent"))...))
	for _, c := range []struct{ langue, attendu string }{
		{"en", `scripts/cisco/ios/stockage/relais.yaml : roles: "inventaire-stockage" removed in 1.0.0, no screen uses it: remove it from the manifest` + "\nscripts/x/relais.yaml : nom: missing"},
		{"es", `scripts/cisco/ios/stockage/relais.yaml : roles: "inventaire-stockage" retirado en 1.0.0, ninguna pantalla lo usa: quítelo del manifiesto` + "\nscripts/x/relais.yaml : nom: ausente"},
		{"fr", texte},
	} {
		if g := traduireErreur(c.langue, texte); g != c.attendu {
			t.Errorf("%s :\n%s\nattendu :\n%s", c.langue, g, c.attendu)
		}
	}
	if g := traduireErreur("en", errRevisionGitHub.Error()); g != "Unreadable GitHub revision" {
		t.Errorf("révision : %q", g)
	}
	if g := traduireErreur("es", errRevisionGitHub.Error()); g != "Revisión de GitHub ilegible" {
		t.Errorf("révision : %q", g)
	}
	if g := traduireErreur("fr", errRevisionGitHub.Error()); g != "Révision GitHub illisible" {
		t.Errorf("révision : %q", g)
	}
	// Valeurs gardées, message inconnu tel quel.
	if g := traduireErreur("en", "a/b.cfg : fichier de plus de 16 Mio\nx : open y: permission denied"); g != "a/b.cfg : file larger than 16 MiB\nx : open y: permission denied" {
		t.Errorf("valeurs : %q", g)
	}
}

// TestPageErreurTraduite : la liste des sources passe l'erreur gardée
// par traduireErreur.
func TestPageErreurTraduite(t *testing.T) {
	d := apptest.Deps(t)
	id := officielle(t, d)
	if _, err := d.DB.Exec(`UPDATE sources SET erreur = ? WHERE id = ?`, errRevisionGitHub.Error(), id); err != nil {
		t.Fatal(err)
	}
	if corps := page(t, d)(admin(t, d), "GET", "/settings/sources", nil).Body.String(); !strings.Contains(corps, "Révision GitHub illisible") {
		t.Errorf("erreur non traduite :\n%s", corps)
	}
}

// verifierTraductions : chaque ligne, produite par le vrai code, se
// traduit en anglais et en espagnol (texte changé, aucune clé brute) et se
// relit en français à l'identique, à la majuscule initiale près.
func verifierTraductions(t *testing.T, messages []string) {
	t.Helper()
	for _, m := range messages {
		for _, l := range []string{"en", "es"} {
			if g := traduireErreur(l, m); g == m || strings.Contains(g, "sources.") || strings.Contains(g, "scripts.") {
				t.Errorf("%s non traduit : %q → %q", l, m, g)
			}
		}
		if g := traduireErreur("fr", m); g != m {
			r, n := utf8.DecodeRuneInString(m)
			if g != string(unicode.ToUpper(r))+m[n:] {
				t.Errorf("fr : %q → %q", m, g)
			}
		}
	}
}

// lignesDe ajoute aux messages les lignes de chaque erreur.
func lignesDe(t *testing.T, messages *[]string, errs ...error) {
	t.Helper()
	if len(errs) == 0 {
		t.Fatal("erreur attendue")
	}
	for _, err := range errs {
		if err == nil {
			t.Fatal("erreur attendue")
		}
		// Une ligne, une faute, sauf l'en-tête du dépôt : fautes jointes
		// par « ; », traduites chacune.
		for _, l := range strings.Split(texteRefus([]error{err}), "\n") {
			*messages = append(*messages, strings.Split(l, " ; ")...)
		}
	}
}

// borner donne n à *v jusqu'à la fin du test.
func borner[T any](t *testing.T, v *T, n T) {
	vieux := *v
	*v = n
	t.Cleanup(func() { *v = vieux })
}

// TestErreursExtractionTraduites : chaque refus d'une archive de source
// a sa traduction.
func TestErreursExtractionTraduites(t *testing.T) {
	var messages []string
	extrait := func(archive []byte) {
		t.Helper()
		lignesDe(t, &messages, extraire(bytes.NewReader(archive), t.TempDir()))
	}
	extrait([]byte("pas une archive"))
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	gz.Write([]byte("pas un tar, mais du gzip valide, assez long pour un en-tête tar de 512 octets"))
	gz.Close()
	extrait(b.Bytes())
	for _, e := range [][]entree{
		{{nom: "depot/../x", contenu: []byte("x")}},
		{{nom: "depot/x", typ: tar.TypeSymlink, lien: "/etc/passwd"}},
		{{nom: "depot/x", typ: tar.TypeFifo}},
		{{nom: "x", contenu: []byte("x")}},
		{{nom: "depot/x", contenu: []byte("a")}, {nom: "depot/x", contenu: []byte("b")}},
	} {
		extrait(targz(t, e))
	}
	t.Run("bornes", func(t *testing.T) {
		borner(t, &maxEntrees, 1)
		extrait(targz(t, []entree{{nom: "depot/a", contenu: []byte("a")}, {nom: "depot/b", contenu: []byte("b")}}))
	})
	t.Run("fichier", func(t *testing.T) {
		borner(t, &maxFichier, 1<<20)
		extrait(targz(t, []entree{{nom: "depot/a", contenu: make([]byte, 2<<20)}}))
	})
	t.Run("total", func(t *testing.T) {
		borner(t, &maxTotal, 1<<20)
		extrait(targz(t, []entree{{nom: "depot/a", contenu: make([]byte, 600<<10)}, {nom: "depot/b", contenu: make([]byte, 600<<10)}}))
	})
	t.Run("archive", func(t *testing.T) {
		borner(t, &maxArchive, 1<<20)
		aleatoire := make([]byte, 2<<20)
		rand.Read(aleatoire)
		extrait(targz(t, []entree{{nom: "depot/a", contenu: aleatoire}}))
	})
	verifierTraductions(t, messages)
}

// TestErreursLectureTraduites : chaque refus de la lecture d'un dépôt
// (en-tête, éléments, fichiers) a sa traduction.
func TestErreursLectureTraduites(t *testing.T) {
	var messages []string
	fatale := func(racine string) {
		t.Helper()
		_, _, err := lire(racine)
		lignesDe(t, &messages, err)
	}
	refus := func(racine string) {
		t.Helper()
		_, errs, err := lire(racine)
		if err != nil {
			t.Fatal(err)
		}
		lignesDe(t, &messages, errs...)
	}

	racine := copier(t)
	os.Rename(filepath.Join(racine, "relais-library.yaml"), filepath.Join(racine, "ancien.yaml"))
	fatale(racine)
	for _, y := range []string{"format: [\n", "format: 2\n"} {
		racine = copier(t)
		ecrire(t, filepath.Join(racine, "relais-library.yaml"), y)
		fatale(racine)
	}
	t.Run("trop long", func(t *testing.T) {
		borner(t, &maxYAML, 10)
		fatale(copier(t))
	})

	racine = copier(t)
	os.Symlink("/etc/passwd", filepath.Join(racine, "lien"))
	if err := syscall.Mkfifo(filepath.Join(racine, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	ecrire(t, filepath.Join(racine, "scripts/a/sans-exe/relais.yaml"), "nom: Sans exécutable\npublic: technicien\n")
	ecrire(t, filepath.Join(racine, "scripts/a/diagnostic/relais.yaml"), "nom: Doublon\npublic: technicien\n")
	ecrire(t, filepath.Join(racine, "scripts/a/diagnostic/run.sh"), "#!/bin/sh\n")
	ecrire(t, filepath.Join(racine, "scripts/a/retire/relais.yaml"), "nom: X\npublic: client\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n")
	ecrire(t, filepath.Join(racine, "scripts/a/casse/relais.yaml"), "public: tous\n")
	ecrire(t, filepath.Join(racine, "configs/a/vide/fichier.yaml"), "notes: x\n")
	ecrire(t, filepath.Join(racine, "configs/a/remonte/fichier.yaml"), "nom: R\nfichier: ../a.cfg\ntype: config\n")
	ecrire(t, filepath.Join(racine, "configs/a/sans-fichier/fichier.yaml"), "nom: S\nfichier: absent.cfg\ntype: config\n")
	ecrire(t, filepath.Join(racine, "configs/a/illisible/fichier.yaml"), "nom: [\n")
	refus(racine)

	t.Run("tailles", func(t *testing.T) {
		borner(t, &maxFichier, 11<<20)
		racine := copier(t)
		ecrire(t, filepath.Join(racine, "gros.bin"), strings.Repeat("x", 11<<20+1))
		ecrire(t, filepath.Join(racine, "configs/a/gros/fichier.yaml"), "nom: G\nfichier: g.bin\ntype: config\n")
		ecrire(t, filepath.Join(racine, "configs/a/gros/g.bin"), strings.Repeat("x", 11<<20+1))
		// Script de plus de scripts.TailleMaxArchive une fois zippé.
		ecrire(t, filepath.Join(racine, "scripts/a/lourd/relais.yaml"), "nom: Lourd\npublic: technicien\n")
		ecrire(t, filepath.Join(racine, "scripts/a/lourd/run.sh"), "#!/bin/sh\n")
		for _, n := range []string{"a.bin", "b.bin"} {
			aleatoire := make([]byte, scripts.TailleMaxArchive/2+1<<20)
			rand.Read(aleatoire)
			ecrire(t, filepath.Join(racine, "scripts/a/lourd", n), string(aleatoire))
		}
		refus(racine)
	})
	verifierTraductions(t, messages)
}

// TestErreursSynchroTraduites : erreurs de téléchargement, de type de
// source et de stockage.
func TestErreursSynchroTraduites(t *testing.T) {
	var messages []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boucle", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/boucle", http.StatusFound) })
	mux.HandleFunc("GET /http", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://exemple.test/", http.StatusFound)
	})
	mux.HandleFunc("GET /absent", http.NotFound)
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	ancien := racinesTLS
	t.Cleanup(func() { racinesTLS = ancien })
	racinesTLS = x509.NewCertPool()
	racinesTLS.AddCert(srv.Certificate())
	for _, chemin := range []string{"/boucle", "/http", "/absent"} {
		_, err := demander(context.Background(), nouveauClient(func(*http.Request) {}), srv.URL+chemin, nil, false)
		lignesDe(t, &messages, err)
	}
	_, err := demander(context.Background(), nouveauClient(func(*http.Request) {}), "http://exemple.test/", nil, false)
	lignesDe(t, &messages, err, errRevisionGitHub)

	d := apptest.Deps(t)
	lignesDe(t, &messages, synchroniser(context.Background(), d, Source{Nom: "X", Type: "ftp"}, ""))
	ecrire(t, filepath.Join(d.Cfg.Donnees, "sources/1/1.rlv"), "x")
	lignesDe(t, &messages, ecrireChiffre(d, "sources/1/1.rlv", strings.NewReader("y")))
	verifierTraductions(t, messages)
}

// TestFormatsSourcesDansLaTable : chaque message écrit dans le code des
// sources est dans la table de traduction : un message ajouté sans
// traduction fait échouer ce test.
func TestFormatsSourcesDansLaTable(t *testing.T) {
	formats := i18ntest.FormatsDErreur(t, []string{"extraction.go", "github.go", "archive.go", "synchro.go", "stockage.go"})
	if len(formats) == 0 {
		t.Fatal("aucun format relevé")
	}
	connus := map[string]bool{}
	for _, e := range erreursSources {
		connus[e.Format] = true
	}
	for _, e := range scripts.ErreursManifeste {
		connus[e.Format] = true
	}
	// ErrEnCours et errDepotVide ne sont jamais gardés.
	ignores := map[string]bool{ErrEnCours.Error(): true, errDepotVide.Error(): true}
	for _, f := range formats {
		if ignores[f.Cle] || connus[f.Cle] || connus[strings.TrimPrefix(f.Cle, "%s : ")] {
			continue
		}
		texte := strings.NewReplacer("%s", "", "%v", "", "%q", "", "%d", "", "%w", "").Replace(f.Cle)
		if strings.IndexFunc(texte, unicode.IsLetter) >= 0 {
			t.Errorf("%s : %q sans traduction", f.Position, f.Cle)
		}
	}
}

// TestJournalEchecTraduit : le détail d'un échec de synchronisation au
// journal (« nom · erreur ») s'affiche traduit, le nom gardé.
func TestJournalEchecTraduit(t *testing.T) {
	detail := "Officielle · archive tar.gz illisible"
	for langue, veut := range map[string]string{
		"en": "Officielle · unreadable tar.gz archive",
		"es": "Officielle · archivo tar.gz ilegible",
		"fr": detail,
	} {
		if g := journal.Detail(langue, "journal.source_sync_failed", detail); g != veut {
			t.Errorf("%s : %q", langue, g)
		}
	}
	if g := journal.Detail("en", "journal.source_synced", "archive tar.gz illisible"); g != "archive tar.gz illisible" {
		t.Errorf("autre action traduite : %q", g)
	}
}
