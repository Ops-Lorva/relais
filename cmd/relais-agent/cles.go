package main

import (
	"bufio"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent"
)

// clesSSH écrit sur sortie les clés admises pour le compte args[0]
// (AuthorizedKeysCommand de sshd, lancée sous relais). Sans clé connue,
// rien : aucune connexion par clé.
func clesSSH(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 1 {
		return nil
	}
	c, err := agent.ChargerCles(dossier)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(sortie)
	for _, l := range c.Autorisees(args[0]) {
		w.WriteString(l + "\n")
	}
	return w.Flush()
}
