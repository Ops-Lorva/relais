package main

import (
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

// commandeSysteme : « relais-agent systeme appliquer », lancée en root par
// relais-systeme.service quand l'agent dépose une demande. Tâche 2.
func commandeSysteme(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 1 || args[0] != "appliquer" {
		return errors.New("usage : relais-agent systeme appliquer")
	}
	r, err := systeme.Appliquer(dossier, systeme.ExecuteurSysteme{}, "/")
	if err != nil {
		return err
	}
	if !r.OK {
		return errors.New(r.Erreur)
	}
	return nil
}
