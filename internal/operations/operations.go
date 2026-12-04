// Package operations prépare sur le hub les opérations que le client
// lance d'un bouton sur la page web locale du boîtier (jalon 6, décisions
// 6 et 7, tâche 4).
//
// Un admin ou un technicien du site prépare : boîtier, connexion déclarée,
// script publié public client, fichier de la bibliothèque, identifiant du
// coffre, accord pour libérer la flash, durée. Le message operation part
// sans aucun secret ; le client ne transmet que l'id (operation.demarrer)
// et ne choisit rien : une opération pour ce boîtier, ni expirée, ni
// annulée, ni déjà lancée, est lancée par executions.LancerSysteme
// (executions.DeclencheurClient) avec ce qui a été préparé, et les secrets
// ne partent qu'à ce moment. Les colonnes lancee_le, terminee_le,
// annulee_le et jusqua de la table operations bloquent les relectures
// d'equipements et de stockagedistant : elles sont tenues à jour ici.
package operations

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"slices"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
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
	// ErrIntrouvable : boîtier ou opération inconnu, révoqué, ou invisible
	// pour l'utilisateur ; opération d'un autre boîtier.
	ErrIntrouvable = errors.New("operations: introuvable")
	// ErrInterdit : l'utilisateur voit le boîtier mais n'est ni admin ni
	// technicien de son site.
	ErrInterdit = errors.New("operations: action réservée aux techniciens du site")
	// ErrDemande : durée hors liste, champ en trop ou manquant.
	ErrDemande = errors.New("operations: demande invalide")
	// ErrPublic : script inconnu, non publié vers le boîtier, ou non public
	// client.
	ErrPublic = errors.New("operations: script non lançable par le client")
	// ErrConnexion : connexion non déclarée sur le boîtier.
	ErrConnexion = errors.New("operations: connexion non déclarée")
	// ErrEquipement : aucun équipement lu sur la connexion, alors que
	// l'image doit être vérifiée (doute : refus en mode client).
	ErrEquipement = errors.New("operations: équipement inconnu sur la connexion")
	// ErrFichier : fichier absent, invisible, d'un autre site ou d'un
	// autre type que celui du script.
	ErrFichier = errors.New("operations: fichier refusé")
	// ErrIncompatible : image hors de la liste de modèles de l'équipement,
	// ou plateforme lue différente (ou inconnue).
	ErrIncompatible = errors.New("operations: image incompatible avec l'équipement")
	// ErrPlace : l'image ne rentre pas, même en libérant les fichiers
	// inactifs.
	ErrPlace = errors.New("operations: place insuffisante")
	// ErrSansAccord : l'image ne rentre qu'en libérant des fichiers
	// inactifs, et la case d'accord n'est pas cochée.
	ErrSansAccord = errors.New("operations: libérer la flash sans accord")
	// ErrIdentifiant : identifiant hors de la portée du boîtier, ou
	// manquant.
	ErrIdentifiant = errors.New("operations: identifiant refusé")
	// ErrExpiree : opération passée son échéance.
	ErrExpiree = errors.New("operations: opération expirée")
	// ErrAnnulee : opération annulée.
	ErrAnnulee = errors.New("operations: opération annulée")
	// ErrDejaLancee : opération déjà lancée (ou terminée).
	ErrDejaLancee = errors.New("operations: opération déjà lancée")
)

// peutPreparer dit si u peut préparer, annuler ou modifier une opération
// sur un boîtier du site siteID : admin, ou technicien de tous les sites ou
// de ce site nommément (boîtier sans site : admin seulement).
func peutPreparer(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien":
		return false
	case u.TousSites:
		return true
	default:
		return siteID != nil && slices.Contains(u.Sites, *siteID)
	}
}

// Register monte /operations, /operations/new, /operations/{id} (lien des
// notifications operation.*) et son annulation ; écoute
// operation.demarrer et execution.fin ; renvoie à chaque connexion d'un
// boîtier ses opérations en attente et ses annulations.
func Register(mux *http.ServeMux, d *app.Deps) {
	d.Agents.SurMessage(agentproto.TOperationDemarrer, func(boitierID int64, m agentproto.Message) {
		var o agentproto.OperationDemarrer
		if err := m.Lire(&o); err != nil {
			log.Printf("operations: operation.demarrer illisible du boîtier %d : %v", boitierID, err)
			return
		}
		surDemarrer(context.Background(), d, boitierID, o.ID)
	})
	// executions est monté avant (internal/web) : l'exécution est close
	// quand ce crochet lit son état ; sinon le suivi périodique la reprend.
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
	// Envoi d'une opération au boîtier : session élevée exigée.
	mux.HandleFunc("POST /operations", auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { preparer(w, r, d) }))
	mux.HandleFunc("GET /operations/{id}", func(w http.ResponseWriter, r *http.Request) { pageFiche(w, r, d) })
	mux.HandleFunc("POST /operations/{id}/cancel", func(w http.ResponseWriter, r *http.Request) { annuler(w, r, d) })
}
