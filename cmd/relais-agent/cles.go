package main

import "io"

// clesSSH écrit sur sortie les clés admises pour le compte args[0]
// (AuthorizedKeysCommand de sshd, lancée sous relais). Sans clé connue,
// rien : aucune connexion par clé. Tâche 8.
func clesSSH(args []string, sortie io.Writer, dossier string) error {
	return nil
}
