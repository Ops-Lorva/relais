package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Ops-Lorva/relais/internal/agent/maj"
)

const usageMaj = "usage : relais-agent maj appliquer | relais-agent maj confiance | sudo relais-agent maj accepter <empreinte>"

// commandeMaj : « relais-agent maj appliquer », lancée en root par
// relais-maj.service quand l'agent dépose une demande : revérification du
// paquet, paquet courant gardé, dpkg -i, attente du fichier sain, retour à
// la version précédente sinon. Le résultat est dans maj/etat.json.
//
// « relais-agent maj confiance », lancée en root par
// relais-maj-confiance.service quand confiance.json change : la copie root
// des clés prend la première clé, puis les seules rotations prouvées.
//
// « sudo relais-agent maj accepter <empreinte> » (compte tech) : la clé de
// publication d'empreinte SHA256 donnée, comparée avec celle du hub, sert
// aussi à vérifier les mises à jour de l'agent.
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
