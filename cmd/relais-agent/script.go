package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

// commandeScript: "relais-agent script deposer <zip>", for a technician
// connected over SSH (relais-tech group): drops a local script through
// the agent's socket, like the menu.
func commandeScript(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 2 || args[0] != "deposer" {
		return errors.New("usage : relais-agent script deposer <zip>")
	}
	f, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer f.Close()
	svc, err := local.Client(cheminSocket)
	if err != nil {
		return fmt.Errorf("socket de l'agent : %w", err)
	}
	s, err := svc.Scripts().DeposerLocal("", f)
	if err != nil {
		return err
	}
	fmt.Fprintf(sortie, "script local déposé : %s %s\n", s.Slug, s.Version)
	return nil
}
