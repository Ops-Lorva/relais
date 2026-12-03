package agentclient_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// lienVersCible pose dir/nom en lien symbolique vers un fichier hors du
// dossier et rend le chemin de ce fichier.
func lienVersCible(t *testing.T, dir, nom string) string {
	t.Helper()
	cible := filepath.Join(t.TempDir(), "cible")
	if err := os.WriteFile(cible, []byte("intact\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cible, filepath.Join(dir, nom)); err != nil {
		t.Fatal(err)
	}
	return cible
}

func TestLireEtatLienRefuse(t *testing.T) {
	dir := t.TempDir()
	lienVersCible(t, dir, "agent.json")
	if _, _, err := agentclient.LireEtat(filepath.Join(dir, "agent.json")); err == nil {
		t.Fatal("agent.json en lien symbolique lu")
	}
}

func TestLireFichierPasRegulier(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "tube"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agentclient.LireFichier(filepath.Join(dir, "tube")); err == nil {
		t.Fatal("tube nommé lu")
	}
	if _, err := agentclient.LireFichier(dir); err == nil {
		t.Fatal("dossier lu")
	}
}

func TestEcrireFichierNeSuitPasLeLien(t *testing.T) {
	dir := t.TempDir()
	cible := lienVersCible(t, dir, "techniciens.json")
	if err := agentclient.EcrireFichier(filepath.Join(dir, "techniciens.json"), []byte("neuf\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cible); string(b) != "intact\n" {
		t.Fatalf("cible du lien écrite : %q", b)
	}
	st, err := os.Lstat(filepath.Join(dir, "techniciens.json"))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st.Mode(), err)
	}
}

func TestOuvrirFichierLienRefuse(t *testing.T) {
	dir := t.TempDir()
	cible := lienVersCible(t, dir, "evenements.jsonl")
	if f, err := agentclient.OuvrirFichier(filepath.Join(dir, "evenements.jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		f.Close()
		t.Fatal("lien symbolique ouvert")
	}
	if b, _ := os.ReadFile(cible); string(b) != "intact\n" {
		t.Fatalf("cible touchée : %q", b)
	}
	if f, err := agentclient.OuvrirFichier(filepath.Join(dir, "neuf"), os.O_WRONLY|os.O_CREATE, 0o600); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
}
