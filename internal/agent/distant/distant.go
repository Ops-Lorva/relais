// Package distant pilote les outils du boîtier depuis le hub : outil.lancer
// et outil.arreter arrivent par le lien agent, la sortie repart en
// outil.ligne puis outil.fin ; une capture est déposée au hub par
// POST /agent/v1/captures. Mêmes validations et limites que les outils
// lancés sur le boîtier.
package distant

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement des messages outil.* par o. client dépose les captures (nil :
// client par défaut) sur la base /agent/v1 rendue par url à chaque dépôt,
// avec le jeton c.Jeton. Bouchon jusqu'à la tâche 6 du jalon 4 : rien
// n'est branché, les messages outil.* sont ignorés.
func Brancher(c *agentclient.Client, o outils.Outils, client *http.Client, url func() string) {}
