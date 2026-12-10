package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"syscall"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// executer: "relais-agent executer <id>", started by
// relais-script@<id>.service under the relais-script account. Task 4.
func executer(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 1 {
		return errors.New("usage : relais-agent executer <id>")
	}
	if !agentproto.IDExecutionValide(args[0]) {
		return fmt.Errorf("executer : identifiant d'exécution %q invalide", args[0])
	}
	ctx, fin := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer fin()
	return scripts.Executer(ctx, args[0])
}
