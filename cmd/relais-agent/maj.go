package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Ops-Lorva/relais/internal/agent/maj"
)

const usageMaj = "usage : relais-agent maj appliquer | relais-agent maj confiance | sudo relais-agent maj accepter <empreinte>"

// commandeMaj: "relais-agent maj appliquer", run as root by
// relais-maj.service when the agent drops a request: re-verification of
// the package, current package kept, dpkg -i, wait for the healthy file,
// otherwise back to the previous version. The result is in maj/etat.json.
//
// "relais-agent maj confiance", run as root by
// relais-maj-confiance.service when confiance.json changes: the root copy
// of the keys takes the first key, then only the proven rotations.
//
// "sudo relais-agent maj accepter <fingerprint>" (tech account): the
// publication key with the given SHA256 fingerprint, compared with the
// hub's, is also used to verify the agent's updates.
func commandeMaj(args []string, sortie io.Writer, dossier string) error {
	switch {
	case len(args) == 1 && args[0] == "appliquer":
		return maj.Appliquer(dossier)
	case len(args) == 1 && args[0] == "confiance":
		return maj.Confiance(dossier)
	case len(args) == 2 && args[0] == "accepter":
		par := os.Getenv("SUDO_USER")
		if par == "" {
			par = "root"
		}
		id, err := maj.Accepter(dossier, args[1], par)
		if err != nil {
			return err
		}
		fmt.Fprintf(sortie, "clé %s acceptée pour les mises à jour de l'agent\n", id)
		return nil
	}
	return errors.New(usageMaj)
}
