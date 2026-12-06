// Package scripts est le moteur de scripts du boîtier : magasin des
// scripts signés (publiés par le hub, vérifiés avec les clés de
// confiance) et des scripts locaux (déposés par un technicien), exécution
// sous le compte relais-script par relais-script@<id>.service, étapes
// (@etape), masquage des secrets, historique local. Contrat :
// docs/en/scripts.md et docs/protocole-agent.md.
//
// Fichiers : magasin.go (archives signées et locales), confiance.go
// (confiance.json), moteur.go (lancement, suivi, arrêt), lanceur.go
// (systemd ou direct, socket de l'exécuteur, « relais-agent executer »),
// masque.go, etapes.go, historique.go, hub.go (messages du hub).
package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Chemins sur le boîtier (docs/en/scripts.md).
const (
	// CheminSocket est la socket où l'exécuteur (relais-agent executer) et
	// la bibliothèque d'aide (relais-agent aide) joignent l'agent, avec le
	// jeton de leur exécution. Dans le RuntimeDirectory relais-script de
	// relais-agent.service, hors de /run/relais.
	CheminSocket = "/run/relais-script/agent.sock"
	// DossierExecutions porte un dossier par exécution (2770
	// relais:relais-script, hérité du dossier 2750), seul endroit
	// inscriptible du script, retiré à sa fin (PurgerExecution).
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
	// ErrDepotIntrus : dépôt TFTP sans adresse connue venu d'une autre
	// adresse que l'équipement, écarté ; suivi de l'adresse.
	ErrDepotIntrus = errors.New("scripts : dépôt TFTP d'une autre adresse que l'équipement, écarté")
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
	Origine       string // agentproto.OrigineHub | OrigineClient (du hub) | OrigineWeb | OrigineSSH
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
	// Aide est le dossier de la bibliothèque d'aide ; vide : DossierAide.
	Aide string
	// Executions est le dossier des exécutions ; vide : DossierExecutions.
	Executions string
	// Envoyer remonte un message au hub, ou le garde en file hors ligne
	// (execution.locale).
	Envoyer func(agentproto.Message) error
	// Console fait entrer un script dans la salle d'un port, pour la
	// bibliothèque d'aide (relais_connect sur une console) ; nil : pas de
	// console.
	Console func(port string, utilisateurID int64, identifiant string) (aide.Console, error)
	// Fenetres sont les fenêtres de dépôt TFTP que les exécutions ouvrent
	// (M2 de l'audit v1) ; nil : aucune, aucun dépôt admis.
	Fenetres *fenetres.Fenetres
}

// Nouveau rend le moteur du boîtier ; il sert Socket jusqu'à la fin de
// ctx. Les scripts tournent sous relais-script par
// relais-script@<id>.service (ou relais-script-reseau@ pour « besoin:
// reseau »). Un état illisible (confiance.json, historique) rend le
// moteur absent.
func Nouveau(ctx context.Context, c Composants) Moteur {
	uid := -1
	if u, err := user.Lookup("relais-script"); err == nil {
		uid, _ = strconv.Atoi(u.Uid)
	} else {
		log.Printf("scripts : compte relais-script : %v", err)
	}
	return nouveauAvec(ctx, c, uid, dansUnite, systemctl)
}

// NouveauAvecSystemd est Nouveau, systemctl remplacé : pour les bancs
// d'essai qui jouent eux-mêmes relais-script@<id>.service (jeton déposé
// dans Dossier/executions, puis ExecuterSur). La socket admet alors l'uid
// courant, sans contrôle de l'unité.
func NouveauAvecSystemd(ctx context.Context, c Composants, systemctl func(args ...string) error) Moteur {
	return nouveauAvec(ctx, c, os.Getuid(), nil, systemctl)
}

func nouveauAvec(ctx context.Context, c Composants, uid int, pair func(pid int, id string) bool, systemctl func(args ...string) error) Moteur {
	srv := nouveauServeur(uid)
	srv.aide = aide.Nouveau(aide.Composants{Dossier: c.Dossier, Console: c.Console, Fenetres: c.Fenetres})
	srv.pair = pair
	srv.fenetres = c.Fenetres
	m, err := nouveauMoteur(ctx, c, &lanceurSystemd{jetons: filepath.Join(c.Dossier, DossierJetons), srv: srv, systemctl: systemctl})
	if err != nil {
		log.Printf("scripts : moteur non disponible : %v", err)
		return Indisponible{}
	}
	m.aide = srv.aide
	go srv.aide.Surveiller(ctx)
	socket := c.Socket
	if socket == "" {
		socket = CheminSocket
	}
	if err := srv.servir(ctx, socket); err != nil {
		log.Printf("scripts : socket %s : %v", socket, err)
	}
	return m
}

// Executer est « relais-agent executer <id> », lancé par
// relais-script@<id>.service sous relais-script : lit son jeton
// (credential jeton), demande sa description à l'agent par CheminSocket,
// lance le script dans le dossier courant (celui de l'exécution) et
// relaie sa sortie.
func Executer(ctx context.Context, id string) error {
	if !agentproto.IDExecutionValide(id) {
		return fmt.Errorf("%w : id %q", ErrDemande, id)
	}
	creds := os.Getenv("CREDENTIALS_DIRECTORY")
	if creds == "" {
		return errors.New("executer : pas de jeton (CREDENTIALS_DIRECTORY absent, lancé hors de relais-script@.service ?)")
	}
	jeton, err := os.ReadFile(filepath.Join(creds, "jeton"))
	if err != nil {
		return err
	}
	dossier, err := os.Getwd()
	if err != nil {
		return err
	}
	return executer(ctx, CheminSocket, id, strings.TrimSpace(string(jeton)), dossier)
}

// ExecuterSur est Executer hors de relais-script@.service, pour les bancs
// d'essai (NouveauAvecSystemd) : socket, jeton et dossier de l'exécution
// donnés.
func ExecuterSur(ctx context.Context, socket, id, jeton, dossier string) error {
	return executer(ctx, socket, id, jeton, dossier)
}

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
