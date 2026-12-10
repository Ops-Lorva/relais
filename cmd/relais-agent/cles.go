package main

import (
	"bufio"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent"
)

// clesSSH writes to sortie the keys allowed for account args[0]
// (sshd's AuthorizedKeysCommand, run as relais). Without a known key,
// nothing: no key-based login.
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
