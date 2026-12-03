package local

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func serviceFichiers(t *testing.T) (Service, string, string) {
	t.Helper()
	dossier, echange := t.TempDir(), t.TempDir()
	return Nouveau(Composants{Dossier: dossier, Echange: echange}), dossier, echange
}

func TestDeposerSansEcraser(t *testing.T) {
	s, _, echange := serviceFichiers(t)
	id := Identite{Identifiant: identTest, Origine: "ssh"}
	if err := os.WriteFile(filepath.Join(echange, "config.txt"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeposerFichier(id, "config.txt", strings.NewReader("remplacé")); !errors.Is(err, ErrExiste) {
		t.Fatalf("%v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(echange, "config.txt")); string(b) != "original" {
		t.Fatalf("écrasé : %q", b)
	}
	// Un lien posé à la place d'un nom n'est pas suivi.
	cible := filepath.Join(t.TempDir(), "cible")
	os.WriteFile(cible, []byte("intact"), 0o600)
	os.Symlink(cible, filepath.Join(echange, "lien.txt"))
	if _, err := s.DeposerFichier(id, "lien.txt", strings.NewReader("x")); !errors.Is(err, ErrExiste) {
		t.Fatalf("lien : %v", err)
	}
	if b, _ := os.ReadFile(cible); string(b) != "intact" {
		t.Fatalf("cible écrite : %q", b)
	}
	if _, _, err := s.OuvrirFichier("echange", "lien.txt"); err == nil {
		t.Fatal("lien suivi à l'ouverture")
	}
	if l, _ := s.Fichiers("echange"); len(l) != 1 || l[0].Nom != "config.txt" {
		t.Fatalf("liste : %+v", l)
	}
}

func TestNomHostile(t *testing.T) {
	s, dossier, echange := serviceFichiers(t)
	for demande, attendu := range map[string]string{
		"../../etc/passwd":    "passwd",
		`..\..\boot.ini`:      "boot.ini",
		".bashrc":             "bashrc",
		"show run;rm -rf.txt": "show_run_rm_-rf.txt",
		"":                    "depot",
	} {
		f, err := s.DeposerFichier(Identite{}, demande, strings.NewReader("x"))
		if err != nil || f.Nom != attendu {
			t.Fatalf("%q → %+v %v", demande, f, err)
		}
		if _, err := os.Stat(filepath.Join(echange, attendu)); err != nil {
			t.Fatalf("%q : %v", demande, err)
		}
	}
	if _, err := s.DeposerFichier(Identite{}, "..", strings.NewReader("x")); !errors.Is(err, ErrExiste) {
		t.Fatalf(".. : %v", err)
	}
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte("{}"), 0o600)
	for _, nom := range []string{"../agent.json", "/etc/passwd", "..", ".", ""} {
		if r, _, err := s.OuvrirFichier("echange", nom); err == nil {
			r.Close()
			t.Fatalf("%q ouvert", nom)
		}
	}
	if _, _, err := s.OuvrirFichier("../", "agent.json"); err == nil {
		t.Fatal("dossier hostile ouvert")
	}
}

func TestDossiersDuBoitier(t *testing.T) {
	s, dossier, _ := serviceFichiers(t)
	for _, d := range []string{"depots", "captures"} {
		os.MkdirAll(filepath.Join(dossier, d), 0o700)
		os.WriteFile(filepath.Join(dossier, d, "a.bin"), []byte("abc"), 0o600)
		os.WriteFile(filepath.Join(dossier, d, ".cache"), []byte("x"), 0o600)
		l, err := s.Fichiers(d)
		if err != nil || len(l) != 1 || l[0].Nom != "a.bin" || l[0].Dossier != d || l[0].Taille != 3 || l[0].Modifie == 0 {
			t.Fatalf("%s : %+v %v", d, l, err)
		}
		r, _, err := s.OuvrirFichier(d, "a.bin")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		r.Close()
		if string(b) != "abc" {
			t.Fatalf("%q", b)
		}
	}
	// Dossier absent : liste vide, pas d'erreur.
	if l, err := Nouveau(Composants{Dossier: t.TempDir(), Echange: filepath.Join(t.TempDir(), "absent")}).Fichiers("echange"); err != nil || len(l) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
}
