package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// lienVersCible pose dir/nom en lien symbolique vers un fichier hors du
// dossier d'état, de contenu valide pour nom, et rend son chemin.
func lienVersCible(t *testing.T, dir, nom, contenu string) string {
	t.Helper()
	cible := filepath.Join(t.TempDir(), "cible")
	if err := os.WriteFile(cible, []byte(contenu), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cible, filepath.Join(dir, nom)); err != nil {
		t.Fatal(err)
	}
	return cible
}

func cibleIntacte(t *testing.T, cible, contenu string) {
	t.Helper()
	if b, _ := os.ReadFile(cible); string(b) != contenu {
		t.Fatalf("cible du lien touchée : %q", b)
	}
}

// Un lien symbolique à la place d'un fichier d'état est refusé, jamais suivi.
func TestLiensSymboliquesRefuses(t *testing.T) {
	m, _ := agentproto.Nouveau(agentproto.TTechnicien, agentproto.ModeTechnicien{Action: "refus"})
	for _, c := range []struct {
		nom, contenu string
		faire        func(dir string) error
	}{
		{fichierFile, "", func(dir string) error { s, _ := OuvrirSpool(dir); return s.Ajouter(m) }},
		{fichierVerrou, "", func(dir string) error { s, _ := OuvrirSpool(dir); return s.Ajouter(m) }},
		{fichierPosition, "0\n", func(dir string) error {
			s, _ := OuvrirSpool(dir)
			return s.Vider(func(agentproto.Message) error { return nil })
		}},
		{fichierTechniciens, "{}\n", func(dir string) error { _, err := ChargerTechniciens(dir); return err }},
		{fichierEssais, "{}\n", func(dir string) error {
			_, err := EntrerTechnicien(dir, "lea", "583920", "local", "local", time.Now())
			return err
		}},
		{fichierVerrouPIN, "", func(dir string) error {
			_, err := EntrerTechnicien(dir, "lea", "583920", "local", "local", time.Now())
			return err
		}},
		{fichierIndex, "[]\n", func(dir string) error {
			_, err := OuvrirFichiers(dir, nil, func() string { return "" }, "")
			return err
		}},
	} {
		t.Run(c.nom, func(t *testing.T) {
			dir := t.TempDir()
			cible := lienVersCible(t, dir, c.nom, c.contenu)
			if err := c.faire(dir); err == nil {
				t.Fatal("lien symbolique accepté")
			}
			cibleIntacte(t, cible, c.contenu)
		})
	}
}
