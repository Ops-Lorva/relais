// Package configs garde l'historique des configurations de chaque
// équipement (chiffré au repos), les compare et masque leurs secrets
// (jalon 6, décision 3, tâche 2).
//
// Bouchon de la tâche 0 : les signatures sont le contrat. Une
// configuration vient d'un dépôt typé de relais_deposer (en-tête
// agentproto.EnteteTypeDepot, reçu par executions.HandlerDepots) ou d'un
// dépôt TFTP remonté par le boîtier (POST
// /agent/v1/depots?origine=tftp, HandlerTFTP).
package configs

import (
	"context"
	"io"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Register monte les pages des configurations (tâche 2).
func Register(mux *http.ServeMux, d *app.Deps) {}

// Deposer garde une configuration déposée par le boîtier : execID
// l'exécution qui l'a produite ("" : dépôt TFTP remonté, origine tftp),
// nom le nom du fichier, typ agentproto.TypeDepotRunning, TypeDepotStartup
// ou TypeDepotAutre. Identique à la précédente de l'équipement (SHA-256) :
// pas de nouvelle version, revue_le avancé.
func Deposer(ctx context.Context, d *app.Deps, boitierID int64, execID string, nom, typ string, r io.Reader) error {
	return nil
}

// HandlerTFTP sert POST /agent/v1/depots?origine=tftp : un fichier écrit
// par un équipement en TFTP sur le boîtier (agentproto.FichierDepose
// annoncé avant), en-têtes agentproto.EnteteNom et EnteteSHA256, rangé
// par Deposer. Bouchon : boîtier authentifié par son jeton, puis 501.
func HandlerTFTP(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := tunnel.BoitierDuJeton(w, r, d); !ok {
			return
		}
		http.Error(w, "dépôt TFTP non pris en charge", http.StatusNotImplemented)
	})
}
