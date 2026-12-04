package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
)

// commandeAide : « relais-agent aide <commande> … », appelée par la
// bibliothèque d'aide (relais.sh, relais.py) depuis un script. Tâche 5.
func commandeAide(args []string, sortie io.Writer, dossier string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage : relais-agent aide <commande> (%s)", strings.Join(aide.Commandes, ", "))
	}
	return aide.Commande(args, entree, sortie)
}
