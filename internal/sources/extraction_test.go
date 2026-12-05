package sources

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// entree est une entrée d'archive de test.
type entree struct {
	nom     string
	typ     byte
	contenu []byte
	lien    string
}

// targz construit une archive tar.gz en mémoire.
func targz(t *testing.T, entrees []entree) []byte {
	t.Helper()
	var b bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	for _, e := range entrees {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.nom, Typeflag: typ, Mode: 0o644, Linkname: e.lien}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.contenu))
		}
		if typ == tar.TypeDir {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write(e.contenu); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// targzDossier met le dossier dans une archive tar.gz, sous le préfixe
// donné (premier niveau, comme les archives de GitHub), avec un en-tête
// global pax comme git archive.
func targzDossier(t *testing.T, dossier, prefixe string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
		PAXRecords: map[string]string{"comment": "0123456789abcdef"}}); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(dossier, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dossier, chemin)
		if e.Name() == ".git" && e.IsDir() {
			return filepath.SkipDir
		}
		nom := prefixe + "/"
		if rel != "." {
			nom += filepath.ToSlash(rel)
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if e.IsDir() {
			if rel != "." {
				nom += "/"
			}
			return tw.WriteHeader(&tar.Header{Name: nom, Typeflag: tar.TypeDir, Mode: 0o755})
		}
		contenu, err := os.ReadFile(chemin)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: nom, Typeflag: tar.TypeReg, Mode: int64(info.Mode().Perm()), Size: int64(len(contenu))}); err != nil {
			return err
		}
		_, err = tw.Write(contenu)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// rienDehors vérifie que le parent de dest ne contient que dest.
func rienDehors(t *testing.T, parent string) {
	t.Helper()
	noms, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(noms) != 1 || noms[0].Name() != "dest" {
		var l []string
		for _, n := range noms {
			l = append(l, n.Name())
		}
		t.Errorf("écrit hors du dossier : %v", l)
	}
}

func TestBornesDuPlan(t *testing.T) {
	if maxArchive != 64<<20 || maxFichier != 16<<20 || maxEntrees != 2000 {
		t.Errorf("bornes : archive %d, fichier %d, entrées %d", maxArchive, maxFichier, maxEntrees)
	}
}

func TestArchiveHostile(t *testing.T) {
	aleatoire := func(n int) []byte {
		b := make([]byte, n)
		rand.Read(b)
		return b
	}
	tropDEntrees := []entree{{nom: "depot/", typ: tar.TypeDir}}
	for i := range 2001 {
		tropDEntrees = append(tropDEntrees, entree{nom: "depot/f" + strconv.Itoa(i), contenu: []byte("x")})
	}
	var grosse []entree
	for i := range 5 {
		grosse = append(grosse, entree{nom: "depot/gros" + strconv.Itoa(i), contenu: aleatoire(13 << 20)})
	}
	cas := []struct {
		nom     string
		entrees []entree
		attendu string
	}{
		{"remontée", []entree{{nom: "depot/../x", contenu: []byte("x")}}, "chemin"},
		{"remontée profonde", []entree{{nom: "depot/a/../../x", contenu: []byte("x")}}, "chemin"},
		{"absolu", []entree{{nom: "/etc/x", contenu: []byte("x")}}, "chemin"},
		{"absolu sous la racine", []entree{{nom: "depot//etc/x", contenu: []byte("x")}}, "chemin"},
		{"lien symbolique", []entree{{nom: "depot/x", typ: tar.TypeSymlink, lien: "/etc/passwd"}}, "lien"},
		{"lien physique", []entree{{nom: "depot/x", typ: tar.TypeLink, lien: "depot/y"}}, "lien"},
		{"FIFO", []entree{{nom: "depot/x", typ: tar.TypeFifo}}, "spécial"},
		{"périphérique", []entree{{nom: "depot/x", typ: tar.TypeChar}}, "spécial"},
		{"2 001 entrées", tropDEntrees, "entrées"},
		{"fichier de 17 Mio", []entree{{nom: "depot/gros", contenu: make([]byte, 17<<20)}}, "16 Mio"},
		{"archive de 65 Mio", grosse, "64 Mio"},
		{"fichier hors du dossier racine", []entree{{nom: "x", contenu: []byte("x")}}, "racine"},
		{"doublon", []entree{{nom: "depot/x", contenu: []byte("a")}, {nom: "depot/x", contenu: []byte("b")}}, "double"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			if err := os.Mkdir(dest, 0o700); err != nil {
				t.Fatal(err)
			}
			err := extraire(bytes.NewReader(targz(t, c.entrees)), dest)
			if err == nil {
				t.Fatal("archive acceptée")
			}
			if !strings.Contains(err.Error(), c.attendu) {
				t.Errorf("erreur %q, %q attendu", err, c.attendu)
			}
			rienDehors(t, parent)
			if _, err := os.Lstat("/etc/x"); err == nil && c.nom == "absolu" {
				t.Error("/etc/x écrit")
			}
		})
	}
}

func TestExtraireRetireLePremierNiveau(t *testing.T) {
	dest := t.TempDir()
	if err := extraire(bytes.NewReader(targzDossier(t, "testdata/catalogue", "Ops-Lorva-relais-library-0123abc")), dest); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "scripts/cisco/ios/diagnostic/relais.yaml"))
	if err != nil || !strings.Contains(string(b), "Diagnostic") {
		t.Fatalf("relais.yaml : %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "relais-library.yaml")); err != nil {
		t.Fatal(err)
	}
}

// copier copie le catalogue de test dans un dossier temporaire modifiable.
func copier(t *testing.T) string {
	t.Helper()
	dest := t.TempDir()
	if err := os.CopyFS(dest, os.DirFS("testdata/catalogue")); err != nil {
		t.Fatal(err)
	}
	return dest
}

func ecrire(t *testing.T, chemin, contenu string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(chemin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chemin, []byte(contenu), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLireCatalogue(t *testing.T) {
	elements, errs, err := lire("testdata/catalogue")
	if err != nil || len(errs) > 0 {
		t.Fatalf("catalogue refusé : %v %v", err, errs)
	}
	if len(elements) != 2 {
		t.Fatalf("%d éléments, 2 attendus", len(elements))
	}
	s, f := elements[0], elements[1]
	if s.Type != "script" {
		s, f = f, s
	}
	if s.Type != "script" || s.Chemin != "scripts/cisco/ios/diagnostic" || s.Dossier != "cisco/ios" || s.Nom != "Diagnostic" || s.Version != "1.0.0" {
		t.Errorf("script : %+v", s)
	}
	if !strings.Contains(s.Manifeste, "compatibilite") || s.SHA512 == "" || s.MD5 == "" || s.Taille == 0 {
		t.Errorf("script : %+v", s)
	}
	if f.Type != "fichier" || f.Chemin != "configs/cisco/ios/switch-acces/switch-acces.cfg" || f.Dossier != "cisco/ios" || f.Nom != "Switch d'accès" || f.Fichier != "switch-acces.cfg" {
		t.Errorf("fichier : %+v", f)
	}
	if f.Taille != int64(len("hostname switch-acces\n!\nend\n")) {
		t.Errorf("taille du fichier : %d", f.Taille)
	}
}

func TestZipDeterministe(t *testing.T) {
	a, _, _ := lire("testdata/catalogue")
	b, _, _ := lire(copier(t))
	for i := range a {
		if a[i].SHA512 != b[i].SHA512 {
			t.Errorf("%s : empreinte instable", a[i].Chemin)
		}
	}
}

func TestManifesteInvalideIgnore(t *testing.T) {
	racine := copier(t)
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/casse/relais.yaml"), "nom: Cassé\npublic: tous\nexecutable: run.sh\n")
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/sans-exe/relais.yaml"), "nom: Sans exécutable\npublic: technicien\nexecutable: run.sh\n")
	ecrire(t, filepath.Join(racine, "scripts/tiers/diagnostic/relais.yaml"), "nom: Doublon\npublic: technicien\nexecutable: run.sh\n")
	ecrire(t, filepath.Join(racine, "scripts/tiers/diagnostic/run.sh"), "#!/bin/sh\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/sans-fichier/fichier.yaml"), "nom: Sans fichier\nfichier: absent.cfg\ntype: config\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/sans-type/fichier.yaml"), "nom: Sans type\nfichier: a.cfg\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/sans-type/a.cfg"), "end\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/remonte/fichier.yaml"), "nom: Remonte\nfichier: ../a.cfg\ntype: config\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/illisible/fichier.yaml"), "nom: [\n")

	elements, errs, err := lire(racine)
	if err != nil {
		t.Fatal(err)
	}
	if len(elements) != 2 {
		t.Errorf("%d éléments, 2 attendus", len(elements))
	}
	tout := ""
	for _, e := range errs {
		tout += e.Error() + "\n"
	}
	for _, attendu := range []string{
		"scripts/cisco/ios/casse/relais.yaml : public",
		"scripts/cisco/ios/sans-exe/relais.yaml : executable",
		"scripts/tiers/diagnostic/relais.yaml : identifiant diagnostic",
		"configs/cisco/ios/sans-fichier/fichier.yaml : fichier",
		"configs/cisco/ios/sans-type/fichier.yaml : type",
		"configs/cisco/ios/remonte/fichier.yaml : fichier",
		"configs/cisco/ios/illisible/fichier.yaml",
	} {
		if !strings.Contains(tout, attendu) {
			t.Errorf("erreur absente : %q\n%s", attendu, tout)
		}
	}
}

func TestVerifierDossier(t *testing.T) {
	if errs := VerifierDossier("testdata/catalogue"); errs != nil {
		t.Errorf("catalogue valide refusé : %v", errs)
	}

	racine := copier(t)
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/casse/relais.yaml"), "nom: Cassé\n")
	if errs := VerifierDossier(racine); len(errs) == 0 {
		t.Error("manifeste invalide accepté")
	}

	// Rôle retiré en 1.0.0 : message clair.
	racine = copier(t)
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/stockage/relais.yaml"), "nom: Stockage\npublic: technicien\nexecutable: run.sh\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n")
	ecrire(t, filepath.Join(racine, "scripts/cisco/ios/stockage/run.sh"), "#!/bin/sh\n")
	if errs := VerifierDossier(racine); len(errs) != 1 || !strings.Contains(errs[0].Error(), `"inventaire-stockage" retiré`) {
		t.Errorf("rôle retiré : %v", errs)
	}

	racine = copier(t)
	os.Rename(filepath.Join(racine, "relais-library.yaml"), filepath.Join(racine, "ancien.yaml"))
	if errs := VerifierDossier(racine); len(errs) != 1 || !strings.Contains(errs[0].Error(), "relais-library.yaml") {
		t.Errorf("sans relais-library.yaml : %v", errs)
	}

	racine = copier(t)
	ecrire(t, filepath.Join(racine, "relais-library.yaml"), "format: 2\nnom: X\ndescription: Y\n")
	if errs := VerifierDossier(racine); len(errs) == 0 || !strings.Contains(errs[0].Error(), "format") {
		t.Errorf("format 2 : %v", errs)
	}

	racine = copier(t)
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/gros/fichier.yaml"), "nom: Gros\nfichier: gros.bin\ntype: config\n")
	ecrire(t, filepath.Join(racine, "configs/cisco/ios/gros/gros.bin"), strings.Repeat("x", 16<<20+1))
	if errs := VerifierDossier(racine); len(errs) == 0 || !strings.Contains(errs[0].Error(), "16 Mio") {
		t.Errorf("fichier de plus de 16 Mio : %v", errs)
	}

	// Sans « executable » : run.sh, s'il est dans le dossier.
	racine = copier(t)
	ecrire(t, filepath.Join(racine, "scripts/tiers/defaut/relais.yaml"), "nom: Par défaut\npublic: technicien\n")
	ecrire(t, filepath.Join(racine, "scripts/tiers/defaut/run.sh"), "#!/bin/sh\n")
	if errs := VerifierDossier(racine); errs != nil {
		t.Errorf("run.sh par défaut refusé : %v", errs)
	}
	ecrire(t, filepath.Join(racine, "scripts/tiers/sans-run/relais.yaml"), "nom: Sans run.sh\npublic: technicien\n")
	ecrire(t, filepath.Join(racine, "scripts/tiers/sans-run/go.sh"), "#!/bin/sh\n")
	if errs := VerifierDossier(racine); len(errs) == 0 || !strings.Contains(errs[0].Error(), "run.sh") {
		t.Errorf("sans run.sh : %v", errs)
	}

	if errs := VerifierDossier(filepath.Join(t.TempDir(), "absent")); len(errs) == 0 {
		t.Error("dossier absent accepté")
	}
}
