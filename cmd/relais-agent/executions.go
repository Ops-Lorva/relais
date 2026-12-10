package main

import (
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
)

// commandeExecutions: "relais-agent executions purger [<id>]", as root.
// With <id> (ExecStopPost of relais-script@<id>.service): the working
// folder of that execution; without (relais-executions-purge.service):
// the orphan folders older than scripts.AgeMaxExecution.
func commandeExecutions(args []string, _ io.Writer, _ string) error {
	if len(args) < 1 || len(args) > 2 || args[0] != "purger" {
		return errors.New("usage : relais-agent executions purger [<id>]")
	}
	if len(args) == 2 {
		return scripts.PurgerExecution(dossierExecutions, args[1])
	}
	return scripts.PurgerOrphelins(dossierExecutions)
}
