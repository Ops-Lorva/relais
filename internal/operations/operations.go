// Package operations prepares on the hub the operations the customer
// launches with a button on the box's local web page (milestone 6,
// decisions 6 and 7, task 4).
//
// An admin or a technician of the site prepares: box, one of its
// connections (console or declared address), customer-public published
// script, library file, vault credential, consent to free the flash,
// targeted models, duration. The model and the space are checked at
// launch by the script (0.7 redesign: no inventory). The operation message goes out
// without any secret; the customer only passes on the id
// (operation.demarrer) and chooses nothing: an operation for this box,
// neither expired, nor cancelled, nor already launched, is launched by
// executions.LancerSysteme (executions.DeclencheurClient) with what was
// prepared, and the secrets only go out at that moment. The lancee_le,
// terminee_le, annulee_le and jusqua columns of the operations table are
// kept up to date here.
package operations

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

var (
	// ErrIntrouvable: box or operation unknown, revoked, or invisible to the
	// user; operation of another box.
	ErrIntrouvable = errors.New("operations: introuvable")
	// ErrInterdit: the user sees the box but is neither admin nor technician
	// of its site.
	ErrInterdit = errors.New("operations: action réservée aux techniciens du site")
	// ErrDemande: duration not in the list, extra or missing field, models
	// outside the script's pattern.
	ErrDemande = errors.New("operations: demande invalide")
	// ErrPublic: script unknown, not published to the box, or not customer
	// public.
	ErrPublic = errors.New("operations: script non lançable par le client")
	// ErrConnexion: neither a console of the box nor a non-removed declared
	// address.
	ErrConnexion = errors.New("operations: connexion non déclarée")
	// ErrFichier: file absent, invisible, of another site or of a type other
	// than the script's.
	ErrFichier = errors.New("operations: fichier refusé")
	// ErrIdentifiant: credential outside the box's scope, or missing.
	ErrIdentifiant = errors.New("operations: identifiant refusé")
	// ErrExpiree: operation past its deadline.
	ErrExpiree = errors.New("operations: opération expirée")
	// ErrAnnulee: operation cancelled.
	ErrAnnulee = errors.New("operations: opération annulée")
	// ErrDejaLancee: operation already launched (or finished).
	ErrDejaLancee = errors.New("operations: opération déjà lancée")
	// ErrAgentAncien: the box's agent predates
	// agentproto.VersionAgentOperations and would ignore the operation.
	ErrAgentAncien = errors.New("operations: agent antérieur à 0.6.0")
	// ErrIdentifiantArchive: the targeted credential is archived (old global
	// that migration 730 could not attach to any site); the operation is to
	// be prepared again.
	ErrIdentifiantArchive = errors.New("operations: identifiant archivé, opération à préparer de nouveau")
	// ErrLite: the box runs the lite agent, which runs no operation.
	ErrLite = errors.New("operations: lite agent")
)

// peutPreparer says whether u can prepare, cancel or modify an operation
// on a box of site siteID: admin, or technician of all sites or of this
// site by name (box without a site: admin only): auth.PeutAgir, with the
// scripts.lancer right.
func peutPreparer(u *app.Utilisateur, siteID *int64) bool {
	return auth.PeutAgir(u, siteID) && u.Peut(droits.ScriptsLancer)
}

// Register mounts /operations, /operations/new, /operations/{id} (link of
// the operation.* notifications) and its cancellation; listens to
// operation.demarrer and execution.fin; sends each connecting box its
// pending operations and its cancellations.
func Register(mux *http.ServeMux, d *app.Deps) {
	d.Agents.SurMessage(agentproto.TOperationDemarrer, func(boitierID int64, m agentproto.Message) {
		var o agentproto.OperationDemarrer
		if err := m.Lire(&o); err != nil {
			log.Printf("operations: operation.demarrer illisible du boîtier %d : %v", boitierID, err)
			return
		}
		surDemarrer(context.Background(), d, boitierID, o.ID)
	})
	// executions is mounted before (internal/web): the execution is closed
	// when this hook reads its state; otherwise the periodic tracking takes
	// it up.
	d.Agents.SurMessage(agentproto.TExecutionFin, func(boitierID int64, m agentproto.Message) {
		var f agentproto.ExecutionFin
		if err := m.Lire(&f); err != nil || f.ID == "" {
			return
		}
		if err := conclureExecution(context.Background(), d, boitierID, f.ID); err != nil {
			log.Printf("operations: fin de %s : %v", f.ID, err)
		}
	})
	d.Agents.SurConnexion(func(boitierID int64) {
		if err := renvoyer(context.Background(), d, boitierID); err != nil {
			log.Printf("operations: renvoi au boîtier %d : %v", boitierID, err)
		}
	})
	mux.HandleFunc("GET /operations", func(w http.ResponseWriter, r *http.Request) { pageListe(w, r, d) })
	mux.HandleFunc("GET /operations/new", func(w http.ResponseWriter, r *http.Request) { pagePreparer(w, r, d) })
	// Sending an operation to the box: elevated session required.
	mux.HandleFunc("POST /operations", auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { preparer(w, r, d) }))
	mux.HandleFunc("GET /operations/{id}", func(w http.ResponseWriter, r *http.Request) { pageFiche(w, r, d) })
	mux.HandleFunc("POST /operations/{id}/cancel", func(w http.ResponseWriter, r *http.Request) { annuler(w, r, d) })
}
