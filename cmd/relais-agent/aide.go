package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
)

// sortir ends "relais-agent aide" with its code; replaced in tests.
var sortir = os.Exit

// commandeAide: "relais-agent aide <command> …", called by the helper
// library (relais.sh, relais.py) from a script. Exits with the code from
// docs/en/scripts.md (0 success, 1 expected failure, 2 usage, 3 token
// refused or execution finished), messages on standard error.
func commandeAide(args []string, sortie io.Writer, dossier string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage : relais-agent aide <commande> (%s)", strings.Join(aide.Commandes, ", "))
	}
	if code := aide.Commande(args, entree, sortie, os.Stderr); code != 0 {
		sortir(code)
	}
	return nil
}
