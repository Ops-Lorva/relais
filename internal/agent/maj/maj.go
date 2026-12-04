// Package maj met à jour l'agent du boîtier depuis le hub : téléchargement
// et vérification du paquet (maj.agent), dépôt d'une demande que
// relais-maj.path fait appliquer en root par « relais-agent maj
// appliquer » (revérification avec confiance.json, paquet courant gardé,
// dpkg -i, attente de /run/relais/sain, retour à la version précédente).
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 11.
package maj

import (
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// Chemins (docs/protocole-agent.md, « Mise à jour »).
const (
	// Dossier, dans l'état de l'agent : paquets téléchargés, paquets
	// gardés (paquets/), etat.json.
	Dossier = "maj"
	// FichierDemande, dans Dossier : son changement déclenche
	// relais-maj.path.
	FichierDemande = "demande"
	// CheminSain est écrit par l'agent (version, heure) une fois prêt.
	CheminSain = "/run/relais/sain"
)

// ErrNonImplemente : bouchon, tâche 11 du jalon 5.
var ErrNonImplemente = errors.New("maj : non implémenté")

// Brancher ajoute à c.Gestionnaires le traitement de maj.agent ; url rend
// la base /agent/v1 pour le téléchargement.
func Brancher(c *agentclient.Client, dossier string, url func() string) {}

// Appliquer est « relais-agent maj appliquer », en root
// (relais-maj.service).
func Appliquer(dossier string) error { return ErrNonImplemente }
