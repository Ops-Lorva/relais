package main

import (
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent/maj"
)

// commandeMaj : « relais-agent maj appliquer », lancée en root par
// relais-maj.service quand l'agent dépose une demande : revérification du
// paquet, paquet courant gardé, dpkg -i, attente du fichier sain, retour à
// la version précédente sinon. Le résultat est dans maj/etat.json.
func commandeMaj(args []string, sortie io.Writer, dossier string) error {
	if len(args) != 1 || args[0] != "appliquer" {
		return errors.New("usage : relais-agent maj appliquer")
	}
	return maj.Appliquer(dossier)
}
