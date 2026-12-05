package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
)

// sortir termine « relais-agent aide » avec son code ; remplacé en test.
var sortir = os.Exit

// commandeAide : « relais-agent aide <commande> … », appelée par la
// bibliothèque d'aide (relais.sh, relais.py) depuis un script. Sort avec
// le code de docs/en/scripts.md (0 succès, 1 échec attendu, 2 usage, 3 jeton
// refusé ou exécution finie), messages sur la sortie d'erreur.
func commandeAide(args []string, sortie io.Writer, dossier string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage : relais-agent aide <commande> (%s)", strings.Join(aide.Commandes, ", "))
	}
	if code := aide.Commande(args, entree, sortie, os.Stderr); code != 0 {
		sortir(code)
	}
	return nil
}
