package bibliotheque

import (
	"context"
	"strings"
	"testing"
)

// TestAjoutParLeSysteme : un fichier ajouté sans utilisateur (parID 0,
// dépôt d'une exécution lancée sur le boîtier) est gardé, ajoute_par NULL.
func TestAjoutParLeSysteme(t *testing.T) {
	d, _ := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	id, err := AjouterFichier(context.Background(), d, cisco, "rapport.md", strings.NewReader("# Rapport"), 0)
	if err != nil {
		t.Fatalf("ajout sans utilisateur : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND ajoute_par IS NULL`, id); n != 1 {
		t.Error("ajoute_par n'est pas NULL")
	}
}
