// Package scripts est le moteur de scripts du boîtier : magasin des
// scripts signés (publiés par le hub, vérifiés avec les clés de
// confiance) et des scripts locaux (déposés par un technicien), exécution
// sous le compte relais-script par relais-script@<id>.service, étapes
// (@etape), masquage des secrets, historique local. Contrat :
// docs/scripts.md et docs/protocole-agent.md.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 4. D'ici là, le
// boîtier n'a aucun script et n'en lance aucun.
package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Chemins sur le boîtier (docs/scripts.md).
const (
	// CheminSocket est la socket où l'exécuteur (relais-agent executer) et
	// la bibliothèque d'aide (relais-agent aide) joignent l'agent, avec le
	// jeton de leur exécution. Dans le RuntimeDirectory relais-script de
	// relais-agent.service, hors de /run/relais.
	CheminSocket = "/run/relais-script/agent.sock"
	// DossierExecutions porte un dossier par exécution (2770
	// relais:relais-script, hérité du dossier 2750), seul endroit
	// inscriptible du script.
	DossierExecutions = "/var/lib/relais-script/executions"
	// DossierJetons (dans l'état de l'agent, 0700 relais) porte <id>.jeton,
	// passé à l'unité par LoadCredential=jeton.
	DossierJetons = "executions"
	// DossierAide porte la bibliothèque d'aide (relais.sh, relais.py).
	DossierAide = "/usr/lib/relais/aide"
)

// Variables d'environnement du script, en plus de RELAIS_PARAM_<ID> et
// RELAIS_<ID>_<CHAMP> (agentproto.VariableParam, VariableIdentifiant).
const (
	EnvExecution   = "RELAIS_EXECUTION"
	EnvConnexion   = "RELAIS_CONNEXION"
	EnvConsole     = "RELAIS_CONSOLE"
	EnvDestination = "RELAIS_DESTINATION"
	EnvSocket      = "RELAIS_SOCKET"
	EnvJeton       = "RELAIS_JETON"
	EnvAide        = "RELAIS_AIDE"    // DossierAide/relais.sh
	EnvAidePython  = "RELAIS_AIDE_PY" // DossierAide/relais.py
)

// Erreurs rendues avant de lancer quoi que ce soit.
var (
	ErrIndisponible = errors.New("scripts : moteur non disponible")
	ErrInconnu      = errors.New("scripts : script ou exécution inconnu")
	ErrRefuse       = errors.New("scripts : script non permis en mode client")
	ErrOccupe       = errors.New("scripts : une exécution utilise déjà cette connexion")
	ErrSignature    = errors.New("scripts : archive ou signature refusée")
	ErrArchive      = errors.New("scripts : archive de script invalide")
)

// Script est un script présent sur le boîtier.
type Script struct {
	Slug, Version string
	Nom           string
	Public        string // "client" | "technicien" ; un script local est toujours "technicien"
	Local         bool   // déposé sur le boîtier, non signé
	Manifeste     manifeste.Manifeste
}

// Demande est un lancement. ID vide : l'agent en tire un
// (agentproto.IDExecutionValide). Secrets : clés = noms de variables,
// jamais gardés. Technicien faux (mode client) : seuls les scripts
// permis en mode client se lancent (ErrRefuse sinon).
type Demande struct {
	ID            string
	Slug, Version string
	Local         bool
	Params        map[string]string
	Secrets       map[string]string
	Connexion     string
	Destination   string
	UtilisateurID int64
	Identifiant   string // technicien saisi sur le boîtier, "" depuis le hub
	Origine       string // agentproto.OrigineHub | OrigineWeb | OrigineSSH
	Technicien    bool
	// Script : description signée envoyée par le hub, pour télécharger à
	// la demande un script signé non publié sur ce boîtier ; nil sinon.
	Script *agentproto.ScriptPublie
}

// Cle est une clé de publication annoncée par le hub et refusée, en
// attente d'acceptation par un technicien sur le boîtier.
type Cle struct {
	ID        string
	Empreinte string // affichée pour comparaison avec celle du hub
	Publique  string
	Recue     int64
}

// Moteur est le moteur de scripts, vu par le service local (page web,
// menu) et par le lien au hub.
type Moteur interface {
	// Lister rend les scripts présents ; technicien faux : seulement
	// ceux permis en mode client.
	Lister(technicien bool) []Script
	Lancer(ctx context.Context, d Demande) (id string, err error)
	// Suivre rend les étapes et les lignes (masquées) au fil de l'eau ;
	// les deux canaux fermés, la fin se lit par la fonction.
	Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error)
	Annuler(id string) error
	// Historique rend les dernières exécutions, sans secret.
	Historique() []agentproto.ExecutionLocale
	// Valeurs exécute « --lister champ » (source: script), 10 s au plus.
	Valeurs(ctx context.Context, slug, version, champ string) ([]json.RawMessage, error)
	// DeposerLocal ajoute un script local (archive zip) déposé par le
	// technicien identifiant.
	DeposerLocal(identifiant string, zip io.Reader) (Script, error)
	ClesEnAttente() []Cle
	// AccepterCle rend de confiance la clé en attente d'empreinte donnée.
	AccepterCle(identifiant, empreinte string) error
}

// Composants sont ce dont le moteur a besoin.
type Composants struct {
	Dossier string // état de l'agent
	// Socket est celle de l'exécuteur et de l'aide ; vide : CheminSocket.
	Socket string
	// Executions est le dossier des exécutions ; vide : DossierExecutions.
	Executions string
	// Envoyer remonte un message au hub, ou le garde en file hors ligne
	// (execution.locale).
	Envoyer func(agentproto.Message) error
}

// Nouveau rend le moteur du boîtier ; il sert Socket jusqu'à la fin de
// ctx.
func Nouveau(ctx context.Context, c Composants) Moteur { return Indisponible{} }

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement de scripts, execution.lancer, execution.annuler,
// cle_publication et lister ; url rend la base /agent/v1 pour les
// téléchargements et dépôts.
func Brancher(c *agentclient.Client, m Moteur, url func() string) {}

// Executer est « relais-agent executer <id> », lancé par
// relais-script@<id>.service sous relais-script : lit son jeton
// (credential jeton), demande sa description à l'agent par CheminSocket,
// lance le script et relaie sa sortie.
func Executer(ctx context.Context, id string) error { return ErrIndisponible }

// Indisponible est le moteur absent : aucun script, rien ne se lance.
type Indisponible struct{}

var _ Moteur = Indisponible{}

func (Indisponible) Lister(bool) []Script { return nil }
func (Indisponible) Lancer(context.Context, Demande) (string, error) {
	return "", ErrIndisponible
}
func (Indisponible) Suivre(string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	return nil, nil, nil, ErrInconnu
}
func (Indisponible) Annuler(string) error                     { return ErrInconnu }
func (Indisponible) Historique() []agentproto.ExecutionLocale { return nil }
func (Indisponible) Valeurs(context.Context, string, string, string) ([]json.RawMessage, error) {
	return nil, ErrIndisponible
}
func (Indisponible) DeposerLocal(string, io.Reader) (Script, error) { return Script{}, ErrIndisponible }
func (Indisponible) ClesEnAttente() []Cle                           { return nil }
func (Indisponible) AccepterCle(string, string) error               { return ErrInconnu }
