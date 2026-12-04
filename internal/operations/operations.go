// Package operations prépare sur le hub les opérations que le client
// lance d'un bouton sur la page web locale du boîtier (jalon 6, décisions
// 6 et 7, tâche 4).
//
// Bouchon de la tâche 0 : les signatures sont le contrat. operation part
// sans aucun secret ; à operation.demarrer, une opération pour ce boîtier,
// ni expirée ni annulée, est lancée par executions.LancerSysteme
// (executions.DeclencheurClient) avec son identifiant : les secrets ne
// partent qu'à ce moment.
package operations

import (
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Register écoute operation.demarrer ; la tâche 4 y monte /operations
// et /operations/{id} (lien des notifications operation.*).
func Register(mux *http.ServeMux, d *app.Deps) {
	d.Agents.SurMessage(agentproto.TOperationDemarrer, func(boitierID int64, m agentproto.Message) {
		var o agentproto.OperationDemarrer
		if err := m.Lire(&o); err != nil {
			return
		}
		log.Printf("operations: opération %d du boîtier %d : démarrage ignoré (non pris en charge)", o.ID, boitierID)
	})
}
