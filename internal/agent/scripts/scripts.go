// Package scripts is the box's scripts engine: store of the signed
// scripts (published by the hub, verified with the trusted keys) and of
// the local scripts (dropped by a technician), execution under the
// relais-script account through relais-script@<id>.service, steps
// (@etape), masking of secrets, local history. Contract:
// docs/en/scripts.md and docs/protocole-agent.md.
//
// Files: magasin.go (signed and local archives), confiance.go
// (confiance.json), moteur.go (start, follow, stop), lanceur.go (systemd
// or direct, executor socket, "relais-agent executer"), masque.go,
// etapes.go, historique.go, hub.go (hub messages).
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

// Paths on the box (docs/en/scripts.md).
const (
	// CheminSocket is the socket where the executor (relais-agent executer)
	// and the helper library (relais-agent aide) reach the agent, with their
	// execution's token. In the relais-script RuntimeDirectory of
	// relais-agent.service, outside /run/relais.
	CheminSocket = "/run/relais-script/agent.sock"
	// DossierExecutions holds one folder per execution (2770
	// relais:relais-script, inherited from the 2750 folder), the script's
	// only writable place, removed at its end (PurgerExecution).
	DossierExecutions = "/var/lib/relais-script/executions"
	// DossierJetons (in the agent's state, 0700 relais) holds <id>.jeton,
	// passed to the unit through LoadCredential=jeton.
	DossierJetons = "executions"
	// DossierAide holds the helper library (relais.sh, relais.py).
	DossierAide = "/usr/lib/relais/aide"
)

// Environment variables of the script, in addition to RELAIS_PARAM_<ID>
// and RELAIS_<ID>_<CHAMP> (agentproto.VariableParam,
// VariableIdentifiant).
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

// Errors returned before starting anything.
var (
	ErrIndisponible = errors.New("scripts : moteur non disponible")
	ErrInconnu      = errors.New("scripts : script ou exécution inconnu")
	ErrRefuse       = errors.New("scripts : script non permis en mode client")
	ErrOccupe       = errors.New("scripts : une exécution utilise déjà cette connexion")
	ErrSignature    = errors.New("scripts : archive ou signature refusée")
	ErrArchive      = errors.New("scripts : archive de script invalide")
	// ErrDepotIntrus: TFTP drop without a known address coming from an
	// address other than the device's, discarded; followed by the address.
	ErrDepotIntrus = errors.New("scripts : dépôt TFTP d'une autre adresse que l'équipement, écarté")
)

// Script is a script present on the box.
type Script struct {
	Slug, Version string
	Nom           string
	Public        string // "client" | "technicien"; a local script is always "technicien"
	Local         bool   // dropped on the box, unsigned
	Manifeste     manifeste.Manifeste
}

// Demande is a start. Empty ID: the agent draws one
// (agentproto.IDExecutionValide). Secrets: keys = variable names, never
// kept. Technicien false (client mode): only the scripts allowed in
// client mode start (ErrRefuse otherwise).
type Demande struct {
	ID            string
	Slug, Version string
	Local         bool
	Params        map[string]string
	Secrets       map[string]string
	Connexion     string
	Destination   string
	UtilisateurID int64
	Identifiant   string // technician entered on the box, "" from the hub
	Origine       string // agentproto.OrigineHub | OrigineClient (from the hub) | OrigineWeb | OrigineSSH
	Technicien    bool
	// Script: signed description sent by the hub, to download on demand a
	// signed script not published on this box; nil otherwise.
	Script *agentproto.ScriptPublie
}

// Cle is a publishing key announced by the hub and refused, waiting for
// acceptance by a technician on the box.
type Cle struct {
	ID        string
	Empreinte string // displayed for comparison with the hub's
	Publique  string
	Recue     int64
}

// Moteur is the scripts engine, as seen by the local service (web page,
// menu) and by the link to the hub.
type Moteur interface {
	// Lister returns the scripts present; technicien false: only those
	// allowed in client mode.
	Lister(technicien bool) []Script
	Lancer(ctx context.Context, d Demande) (id string, err error)
	// Suivre returns the steps and the (masked) lines as they come; once both
	// channels are closed, the end is read through the function.
	Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error)
	Annuler(id string) error
	// Historique returns the last executions, without secrets.
	Historique() []agentproto.ExecutionLocale
	// Valeurs runs "--lister champ" (source: script), 10 s at most.
	Valeurs(ctx context.Context, slug, version, champ string) ([]json.RawMessage, error)
	// DeposerLocal adds a local script (zip archive) dropped by technician
	// identifiant.
	DeposerLocal(identifiant string, zip io.Reader) (Script, error)
	ClesEnAttente() []Cle
	// AccepterCle makes trusted the pending key with the given fingerprint.
	AccepterCle(identifiant, empreinte string) error
}

// Composants are what the engine needs.
type Composants struct {
	Dossier string // agent state
	// Socket is the executor's and helper's; empty: CheminSocket.
	Socket string
	// Aide is the folder of the helper library; empty: DossierAide.
	Aide string
	// Executions is the executions folder; empty: DossierExecutions.
	Executions string
	// Envoyer reports a message to the hub, or keeps it in the offline queue
	// (execution.locale).
	Envoyer func(agentproto.Message) error
	// Console lets a script into a port's room, for the helper library
	// (relais_connect on a console); nil: no console.
	Console func(port string, utilisateurID int64, identifiant string) (aide.Console, error)
	// Fenetres are the TFTP drop windows the executions open (M2 of the v1
	// audit); nil: none, no drop admitted.
	Fenetres *fenetres.Fenetres
}

// Nouveau returns the box's engine; it serves Socket until the end of
// ctx. The scripts run under relais-script through
// relais-script@<id>.service (or relais-script-reseau@ for "besoin:
// reseau"). An unreadable state (confiance.json, history) makes the
// engine absent.
func Nouveau(ctx context.Context, c Composants) Moteur {
	uid := -1
	if u, err := user.Lookup("relais-script"); err == nil {
		uid, _ = strconv.Atoi(u.Uid)
	} else {
		log.Printf("scripts : compte relais-script : %v", err)
	}
	return nouveauAvec(ctx, c, uid, dansUnite, systemctl)
}

// NouveauAvecSystemd is Nouveau, with systemctl replaced: for test
// benches that themselves play relais-script@<id>.service (token dropped
// into Dossier/executions, then ExecuterSur). The socket then admits the
// current uid, without checking the unit.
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

// Executer is "relais-agent executer <id>", started by
// relais-script@<id>.service under relais-script: reads its token
// (credential jeton), asks the agent for its description through
// CheminSocket, starts the script in the current folder (the execution's)
// and relays its output.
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

// ExecuterSur is Executer outside relais-script@.service, for test
// benches (NouveauAvecSystemd): socket, token and execution folder given.
func ExecuterSur(ctx context.Context, socket, id, jeton, dossier string) error {
	return executer(ctx, socket, id, jeton, dossier)
}

// Indisponible is the absent engine: no script, nothing starts.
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
