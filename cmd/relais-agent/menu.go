package main

import (
	"errors"
	"fmt"
	"io"
)

// menu est le shell de connexion du compte tech (ForceCommand de sshd) :
// Réseau, Console, Fichiers, Capture, Scan, Hub, Shell, par la socket
// locale. Tâche 12.
func menu(args []string, sortie io.Writer, dossier string) error {
	return fmt.Errorf("menu : %w", errors.ErrUnsupported)
}
