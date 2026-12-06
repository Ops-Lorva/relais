package scripts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// banc de purge : un dossier des exécutions à l'utilisateur courant (root
// sur le boîtier), et un dossier voisin qui ne doit jamais être touché.
func bancPurge(t *testing.T) (dossier, dehors string) {
	t.Helper()
	racine := t.TempDir()
	dossier = filepath.Join(racine, "executions")
	dehors = filepath.Join(racine, "dehors")
	for _, d := range []string{dossier, dehors} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	ecrireFichier(t, filepath.Join(dehors, "garde"), "à garder")
	avant := proprietaireExecutions
	proprietaireExecutions = os.Getuid()
	t.Cleanup(func() { proprietaireExecutions = avant })
	return dossier, dehors
}

func ecrireFichier(t *testing.T, chemin, contenu string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(chemin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chemin, []byte(contenu), 0o600); err != nil {
		t.Fatal(err)
	}
}

func existeChemin(chemin string) bool {
	_, err := os.Lstat(chemin)
	return err == nil
}

// dossierTravail crée le dossier de travail d'une exécution, avec ce qu'un
// script y laisse : configuration lue, sous-dossier, liens vers dehors.
func dossierTravail(t *testing.T, dossier, id, dehors string) string {
	t.Helper()
	d := filepath.Join(dossier, id)
	ecrireFichier(t, filepath.Join(d, "running.cfg"), "enable secret 5 $1$abc\nsnmp-server community secret RO\n")
	ecrireFichier(t, filepath.Join(d, "rapports", "a", "b", "fin.txt"), "ok")
	for nom, cible := range map[string]string{"lien": dehors, "lien-fichier": filepath.Join(dehors, "garde")} {
		if err := os.Symlink(cible, filepath.Join(d, nom)); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// TestPurgerExecution : le dossier de travail d'une exécution finie part
// en entier, sans suivre aucun lien, et rien d'autre.
func TestPurgerExecution(t *testing.T) {
	dossier, dehors := bancPurge(t)
	x1 := dossierTravail(t, dossier, "x-1", dehors)
	x2 := dossierTravail(t, dossier, "x-2", dehors)
	if err := PurgerExecution(dossier, "x-1"); err != nil {
		t.Fatal(err)
	}
	if existeChemin(x1) {
		t.Error("x-1 gardé")
	}
	if !existeChemin(filepath.Join(x2, "running.cfg")) || !existeChemin(filepath.Join(dehors, "garde")) {
		t.Error("purge hors de x-1")
	}
	// Déjà partie (unité relancée, purge rejouée) : rien à faire.
	if err := PurgerExecution(dossier, "x-1"); err != nil {
		t.Errorf("deuxième purge : %v", err)
	}
	// Identifiants qui sortiraient du dossier, ou qui n'en sont pas.
	for _, id := range []string{"", ".", "..", "../dehors", "x-2/../..", "X-2", "-x"} {
		if err := PurgerExecution(dossier, id); err == nil {
			t.Errorf("%q accepté", id)
		}
	}
	// Une entrée qui est un lien n'est pas un dossier d'exécution.
	if err := os.Symlink(dehors, filepath.Join(dossier, "x-3")); err != nil {
		t.Fatal(err)
	}
	if err := PurgerExecution(dossier, "x-3"); err == nil {
		t.Error("lien x-3 accepté")
	}
	if !existeChemin(filepath.Join(dossier, "x-3")) || !existeChemin(filepath.Join(dehors, "garde")) || !existeChemin(x2) {
		t.Error("purge par un lien")
	}
}

// TestPurgerDossierDouteux : un dossier des exécutions qui est un lien,
// ou qui n'est pas à son propriétaire attendu (root), n'est pas purgé.
func TestPurgerDossierDouteux(t *testing.T) {
	dossier, dehors := bancPurge(t)
	dossierTravail(t, dossier, "x-1", dehors)
	lien := filepath.Join(filepath.Dir(dossier), "lien")
	if err := os.Symlink(dossier, lien); err != nil {
		t.Fatal(err)
	}
	if err := PurgerExecution(lien, "x-1"); err == nil {
		t.Error("dossier par un lien accepté")
	}
	racine := filepath.Join(t.TempDir(), "racine")
	if err := os.Symlink(filepath.Dir(dossier), racine); err != nil {
		t.Fatal(err)
	}
	if err := PurgerExecution(filepath.Join(racine, "executions"), "x-1"); err == nil {
		t.Error("chemin traversant un lien accepté")
	}
	proprietaireExecutions = os.Getuid() + 1
	if err := PurgerExecution(dossier, "x-1"); err == nil {
		t.Error("dossier d'un autre propriétaire accepté")
	}
	if !existeChemin(filepath.Join(dossier, "x-1", "running.cfg")) {
		t.Error("x-1 purgé")
	}
}

// TestPurgerOrphelins : passé AgeMaxExecution, un dossier d'exécution
// sans unité active (agent ou boîtier coupé en cours de route, exécution
// d'avant la purge) part ; récent, ou d'une exécution encore active, il
// reste, comme ce qui n'est pas un dossier d'exécution.
func TestPurgerOrphelins(t *testing.T) {
	dossier, dehors := bancPurge(t)
	maintenant := time.Now()
	vieux := maintenant.Add(-AgeMaxExecution - time.Minute)
	for _, id := range []string{"x-vieux", "x-recent", "x-actif"} {
		dossierTravail(t, dossier, id, dehors)
	}
	// Vidés à la fin de leur exécution (ExecStopPost) : retirés sans
	// attendre, sauf exécution encore active.
	for _, id := range []string{"x-vide", "x-vide-actif"} {
		if err := os.Mkdir(filepath.Join(dossier, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ecrireFichier(t, filepath.Join(dossier, "x-fichier"), "")
	ecrireFichier(t, filepath.Join(dossier, "Pas-un-id", "f"), "")
	if err := os.Symlink(dehors, filepath.Join(dossier, "x-lien")); err != nil {
		t.Fatal(err)
	}
	for _, nom := range []string{"x-vieux", "x-actif", "x-fichier", "Pas-un-id", "dehors"} {
		chemin := filepath.Join(dossier, nom)
		if nom == "dehors" {
			chemin = dehors
		}
		if err := os.Chtimes(chemin, vieux, vieux); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(dossier, "x-recent"), maintenant.Add(-time.Hour), maintenant.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	actif := func(id string) bool { return id == "x-actif" || id == "x-vide-actif" }
	if err := purgerOrphelins(dossier, maintenant, actif); err != nil {
		t.Fatal(err)
	}
	for _, nom := range []string{"x-vieux", "x-vide"} {
		if existeChemin(filepath.Join(dossier, nom)) {
			t.Errorf("%s gardé", nom)
		}
	}
	for _, nom := range []string{"x-recent", "x-actif", "x-vide-actif", "x-fichier", "Pas-un-id/f", "x-lien"} {
		if !existeChemin(filepath.Join(dossier, nom)) {
			t.Errorf("%s purgé", nom)
		}
	}
	if !existeChemin(filepath.Join(dehors, "garde")) {
		t.Error("purge hors du dossier")
	}
}
