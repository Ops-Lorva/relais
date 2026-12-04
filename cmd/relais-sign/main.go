// Commande relais-sign : signature hors ligne des scripts et des paquets
// de l'agent, sans hub ni agent (binaire autonome de la Release, Linux,
// macOS et Windows).
//
//	relais-sign keygen --out cle.relais
//	relais-sign sign --key cle.relais --charge <fichier ou ->
//	relais-sign verify --pub <clé publique> --charge <fichier ou -> --sig <signature>
//	relais-sign charge script <zip> <slug> <version>
//	relais-sign version
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 1.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// Version est posée par -ldflags à la construction.
var Version = "dev"

func main() {
	if err := lancer(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "relais-sign :", err)
		os.Exit(1)
	}
}

func lancer(args []string, sortie io.Writer) error {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(sortie, "relais-sign %s\n", Version)
		return nil
	}
	return errors.New("non implémenté (keygen, sign, verify, charge, version)")
}
