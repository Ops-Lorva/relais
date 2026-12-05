package sauvegardes

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const motDePasseTest = "Ceci est un mot de passe d'essai !"

// sceller rend le chemin de l'archive scellée tirée de archive.
func sceller(t *testing.T, archive, motDePasse string) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "scellee-"+filepath.Base(archive))
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := Sceller(archive, f, motDePasse); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dest
}

// TestScelleeRelisible : l'archive scellée se relit et se restaure avec
// son mot de passe ; sans lui, ou avec un autre, elle est refusée.
func TestScelleeRelisible(t *testing.T) {
	d, archive := sauvegarder(t)
	clair, err := Inspecter(archive, "")
	if err != nil {
		t.Fatal(err)
	}
	scellee := sceller(t, archive, motDePasseTest)

	m, err := Inspecter(scellee, motDePasseTest)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m, clair) {
		t.Fatalf("manifeste scellé %+v\nen clair %+v", m, clair)
	}
	if _, err := Inspecter(scellee, ""); !errors.Is(err, ErrMotDePasseRequis) {
		t.Fatalf("sans mot de passe : %v", err)
	}
	if _, err := Inspecter(scellee, "autre"); !errors.Is(err, ErrMauvaisMotDePasse) {
		t.Fatalf("mauvais mot de passe : %v", err)
	}

	cfg := d.Cfg
	cfg.Donnees = filepath.Join(t.TempDir(), "neuf")
	if _, err := Restaurer(context.Background(), cfg, scellee, "", false, instantRestauration); !errors.Is(err, ErrMotDePasseRequis) {
		t.Fatalf("restauration sans mot de passe : %v", err)
	}
	if _, err := Restaurer(context.Background(), cfg, scellee, motDePasseTest, false, instantRestauration); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(cfg.Donnees, "bibliotheque", "ab", "fichier.rlv"))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := d.Cles.Ouvrir(b); err != nil || string(c) != "image IOS" {
		t.Fatalf("fichier restauré : %q, %v", c, err)
	}
}

// TestPasDeZipCrypto : toutes les entrées sont en AES-256 (AE-2), aucune
// en clair ni en ZipCrypto, et l'archive du volume n'est pas modifiée.
func TestPasDeZipCrypto(t *testing.T) {
	_, archive := sauvegarder(t)
	avant, _ := os.ReadFile(archive)
	scellee := sceller(t, archive, motDePasseTest)
	if apres, _ := os.ReadFile(archive); !bytes.Equal(avant, apres) {
		t.Fatal("archive du volume modifiée par le scellement")
	}
	z, err := zip.OpenReader(scellee)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) < 2 {
		t.Fatalf("%d entrées", len(z.File))
	}
	for _, f := range z.File {
		force, methode, ok := lireExtraAES(f.Extra)
		if f.Method != methodeAES || f.Flags&drapeauChiffr == 0 || !ok || force != forceAES256 || methode != zip.Deflate ||
			f.CRC32 != 0 || f.Extra[4] != versionAE2 {
			t.Errorf("%s : méthode %d, drapeaux %#x, extra %x, CRC %#x", f.Name, f.Method, f.Flags, f.Extra, f.CRC32)
		}
	}
	brut, _ := os.ReadFile(scellee)
	if bytes.Contains(brut, []byte(Marqueur)) {
		t.Fatal("manifeste lisible en clair dans l'archive scellée")
	}
}

// TestScelleeAlteree : un octet changé dans les données chiffrées est
// découvert (HMAC) et rien n'est restauré.
func TestScelleeAlteree(t *testing.T) {
	d, archive := sauvegarder(t)
	scellee := sceller(t, archive, motDePasseTest)
	z, err := zip.OpenReader(scellee)
	if err != nil {
		t.Fatal(err)
	}
	f := fichierDe(&z.Reader, "relais.db")
	debut, err := f.DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	z.Close()
	b, _ := os.ReadFile(scellee)
	b[debut+int64(f.CompressedSize64)/2] ^= 0x01
	os.WriteFile(scellee, b, 0o600)

	cfg := d.Cfg
	cfg.Donnees = filepath.Join(t.TempDir(), "neuf")
	if _, err := Restaurer(context.Background(), cfg, scellee, motDePasseTest, false, instantRestauration); err == nil {
		t.Fatal("archive altérée restaurée")
	}
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "relais.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("base posée malgré l'altération : %v", err)
	}
}

// septZip rend la commande 7-Zip du PATH, vide s'il n'y en a pas.
// unzip (Info-ZIP 6.0) ne lit pas l'AES : il n'est pas un témoin valable.
func septZip() string {
	for _, nom := range []string{"7z", "7za", "7zz"} {
		if c, err := exec.LookPath(nom); err == nil {
			return c
		}
	}
	return ""
}

// TestScelleeLueParOutilExterne : 7-Zip teste l'archive scellée avec le
// mot de passe, la refuse avec un autre, et en extrait le manifeste à
// l'identique. Une archive scellée qui ne se rouvre pas ne vaut rien.
func TestScelleeLueParOutilExterne(t *testing.T) {
	sz := septZip()
	if sz == "" {
		t.Skip("7-Zip absent du PATH")
	}
	_, archive := sauvegarder(t)
	scellee := sceller(t, archive, motDePasseTest)

	sortie, err := exec.Command(sz, "t", "-p"+motDePasseTest, scellee).CombinedOutput()
	if err != nil || !strings.Contains(string(sortie), "Everything is Ok") {
		t.Fatalf("7z t : %v\n%s", err, sortie)
	}
	if sortie, err := exec.Command(sz, "t", "-pautre", scellee).CombinedOutput(); err == nil {
		t.Fatalf("7z t accepte un mauvais mot de passe :\n%s", sortie)
	}
	_, clair := lireArchive(t, archive)
	for _, nom := range []string{"manifest.json", "relais.db", "data/sessions/1.cast.rlv"} {
		lu, err := exec.Command(sz, "x", "-so", "-p"+motDePasseTest, scellee, nom).Output()
		if err != nil {
			t.Fatalf("7z x %s : %v", nom, err)
		}
		if sha256.Sum256(lu) != sha256.Sum256(clair[nom]) {
			t.Errorf("%s extrait par 7-Zip différent de l'original", nom)
		}
	}
}

// TestArchiveDe7ZipRelue : une archive chiffrée en AES-256 par 7-Zip se
// relit par Inspecter (lecture indépendante de notre écriture).
func TestArchiveDe7ZipRelue(t *testing.T) {
	sz := septZip()
	if sz == "" {
		t.Skip("7-Zip absent du PATH")
	}
	_, archive := sauvegarder(t)
	_, clair := lireArchive(t, archive)
	dossier := t.TempDir()
	if err := os.WriteFile(filepath.Join(dossier, "manifest.json"), clair["manifest.json"], 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "par-7zip.zip")
	cmd := exec.Command(sz, "a", "-tzip", "-mem=AES256", "-p"+motDePasseTest, dest, "manifest.json")
	cmd.Dir = dossier
	if sortie, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("7z a : %v\n%s", err, sortie)
	}
	m, err := Inspecter(dest, motDePasseTest)
	if err != nil {
		t.Fatal(err)
	}
	if m.Marqueur != Marqueur || len(m.Entrees) == 0 {
		t.Fatalf("manifeste %+v", m)
	}
	if _, err := Inspecter(dest, "autre"); !errors.Is(err, ErrMauvaisMotDePasse) {
		t.Fatalf("mauvais mot de passe : %v", err)
	}
}

// TestPhraseDePasseCourte : Sceller refuse une phrase de moins de
// LongueurMinPhrase caractères (I3 de l'audit v1 : WinZip AES impose
// PBKDF2-SHA1 à 1 000 tours, seule la longueur protège) ; une archive
// scellée avant, d'une phrase plus courte, reste lisible.
func TestPhraseDePasseCourte(t *testing.T) {
	_, archive := sauvegarder(t)
	if err := Sceller(archive, io.Discard, "abcdéfghijk"); !errors.Is(err, ErrPhraseCourte) {
		t.Fatalf("11 caractères : %v", err)
	}
	sceller(t, archive, "abcdéfghijkl") // 12 caractères, 13 octets

	ancienne := filepath.Join(t.TempDir(), "ancienne.zip")
	f, err := os.Create(ancienne)
	if err != nil {
		t.Fatal(err)
	}
	if err := ecrireScellee(archive, f, "abcdefgh"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := Inspecter(ancienne, "abcdefgh"); err != nil {
		t.Fatalf("archive d'une phrase de 8 caractères : %v", err)
	}
}
