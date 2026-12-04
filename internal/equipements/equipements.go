// Package equipements tient les équipements de chaque site : un numéro de
// série = une entrée (console, CDP/LLDP, scan ou à la main), leurs
// connexions, leurs interfaces, VLAN et voisins lus, et les candidats « à
// identifier » (jalon 6, décisions 2 et 5).
//
// Règle du coffre (décision du 04/12) : une connexion n'est déclarée
// (equipement_connexions.declaree = 1) que lue par une exécution dont la
// connexion l'était déjà (une console en pratique) ou ajoutée par un
// humain (candidat manuel) ; la découverte seule (scan, CDP/LLDP, adresse
// lue sur une adresse libre ou un candidat) ne déclare rien, et un
// équipement candidat (equipements.candidat = 1) jamais.
//
// Dépendances : equipements importe executions (LancerSysteme,
// ScriptDeRole, ConnexionDeclaree) et stockagedistant (Ingerer) ; aucun
// des deux ne l'importe.
package equipements

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// ErrIndisponible : relecture impossible (boîtier occupé ou hors ligne,
// opération en cours, aucune connexion ni script de rôle).
var ErrIndisponible = errors.New("equipements: relecture indisponible")

// ErrAgentAncien : l'agent du boîtier précède
// agentproto.VersionAgentOperations et ne remonte pas les lignes
// structurées ; toujours enveloppée dans ErrIndisponible.
var ErrAgentAncien = errors.New("equipements: agent antérieur à 0.6.0")

// ErrInterdit : l'utilisateur voit l'équipement mais n'est ni admin ni
// technicien de son site.
var ErrInterdit = errors.New("equipements: action réservée aux techniciens du site")

// Register écoute execution.donnees (Ingerer, partie par partie), pose
// les listes des formulaires et la relecture au nom d'un utilisateur
// (executions.DefinirSource) et monte les pages :
// /equipment/{id} (fiche, lien des notifications), /sites/{id}/equipment
// (liste du site, candidats, ajout manuel).
func Register(mux *http.ServeMux, d *app.Deps) {
	executions.DefinirSource(d, executions.SourceEquipements{Connexions: Connexions, Interfaces: Interfaces, VLANs: VLANs, Equipement: EquipementDe,
		Relire: func(ctx context.Context, d *app.Deps, u *app.Utilisateur, equipementID int64) (string, error) {
			return RelirePour(ctx, d, u, equipementID, manifeste.RoleInventaire)
		}})
	d.Agents.SurMessage(agentproto.TExecutionDonnees, func(boitierID int64, m agentproto.Message) {
		var x agentproto.ExecutionDonnees
		if err := m.Lire(&x); err != nil || !agentproto.IDExecutionValide(x.ID) || len(x.Lignes) > lignes.ParExecutionMax {
			return
		}
		if err := Ingerer(context.Background(), d, boitierID, x.ID, x.Lignes); err != nil {
			log.Printf("equipements: données de %s : %v", x.ID, err)
		}
	})
	monterPages(mux, d)
}
