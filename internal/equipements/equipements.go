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
	"embed"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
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

// Register monte les pages : /equipment/{id} (fiche, lien des
// notifications), /sites/{id}/equipment (liste du site, candidats, ajout
// manuel). Refonte 0.7 : execution.donnees est écouté par executions
// (donnees.go), qui n'ingère plus rien ; les listes des formulaires sont
// lues en direct (executions/lectures.go). Le paquet sort en F10.
func Register(mux *http.ServeMux, d *app.Deps) {
	monterPages(mux, d)
}
