package main

import (
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
)

// commandeExecutions : « relais-agent executions purger [<id>] », en root.
// Avec <id> (ExecStopPost de relais-script@<id>.service) : le dossier de
// travail de cette exécution ; sans (relais-executions-purge.service) :
// les dossiers orphelins de plus de scripts.AgeMaxExecution.
func commandeExecutions(args []string, _ io.Writer, _ string) error {
	if len(args) < 1 || len(args) > 2 || args[0] != "purger" {
		return errors.New("usage : relais-agent executions purger [<id>]")
	}
	if len(args) == 2 {
		return scripts.PurgerExecution(dossierExecutions, args[1])
	}
	return scripts.PurgerOrphelins(dossierExecutions)
}
