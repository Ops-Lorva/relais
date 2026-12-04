package main

import (
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent/maj"
)

// commandeMaj : « relais-agent maj appliquer », lancée en root par
// relais-maj.service quand l'agent dépose une demande. Tâche 11.
func commandeMaj(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 1 || args[0] != "appliquer" {
		return errors.New("usage : relais-agent maj appliquer")
	}
	return maj.Appliquer(dossier)
}
