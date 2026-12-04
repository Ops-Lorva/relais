// Package operations garde sur le boîtier les opérations préparées par le
// hub (operation, operation.annuler) et les lance au bouton du client :
// operation.demarrer, puis execution.lancer du hub, secrets compris
// (jalon 6, décision 6, tâche 5).
//
// Bouchon de la tâche 0 : les messages sont lus puis ignorés. Une
// opération gardée ne porte jamais de secret (operations.json) ; sans hub
// au lancement, le client voit « hub injoignable ».
package operations

import (
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Service tient les opérations préparées du boîtier.
type Service struct {
	dossier string
}

// Nouveau rend le service des opérations, gardées sous dossier.
func Nouveau(dossier string) *Service { return &Service{dossier: dossier} }

// Gerer traite operation et operation.annuler.
func (s *Service) Gerer(m agentproto.Message) error {
	switch m.Type {
	case agentproto.TOperation:
		var o agentproto.Operation
		return m.Lire(&o)
	case agentproto.TOperationAnnuler:
		var a agentproto.OperationAnnuler
		return m.Lire(&a)
	}
	return nil
}

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement de operation et operation.annuler.
func Brancher(c *agentclient.Client, s *Service) {
	if c.Gestionnaires == nil {
		c.Gestionnaires = map[string]func(agentproto.Message) error{}
	}
	c.Gestionnaires[agentproto.TOperation] = s.Gerer
	c.Gestionnaires[agentproto.TOperationAnnuler] = s.Gerer
}
