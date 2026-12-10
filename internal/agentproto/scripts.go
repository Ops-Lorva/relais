package agentproto

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Scripts, executions, trust and agent update (milestone 5).
// Reference: docs/protocole-agent.md, § "Scripts et exécutions",
// "Confiance" and "Mise à jour"; scripts contract: docs/en/scripts.md.
const (
	// hub → box
	TScripts          = "scripts"
	TExecutionLancer  = "execution.lancer"
	TExecutionAnnuler = "execution.annuler"
	TClePublication   = "cle_publication"
	TMajAgent         = "maj.agent"
	TListerValeurs    = "lister"

	// box → hub
	TScriptsOK       = "scripts.ok"
	TExecutionEtat   = "execution.etat"
	TExecutionSortie = "execution.sortie"
	TExecutionFin    = "execution.fin"
	TExecutionLocale = "execution.locale"
	TConfianceEtat   = "confiance.etat"
	TMajEtat         = "maj.etat"
	TListe           = "liste"
)

// ScriptPublie is a signed script, published to this box. The archive is
// downloaded through GET /agent/v1/scripts/{slug}/{version} (agent
// token); SHA256 is that of the zip archive, Signature (base64) signs the
// relais-script-v1 payload with key CleID.
type ScriptPublie struct {
	Slug      string `json:"slug"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	CleID     string `json:"cle_id"`
	Public    string `json:"public"` // "client" | "technicien"
	Taille    int64  `json:"taille"`
}

// Scripts is the complete list of scripts published to this box,
// versioned like the settings: the box answers scripts.ok once the
// archives are downloaded and verified.
type Scripts struct {
	Version int64          `json:"version"`
	Liste   []ScriptPublie `json:"liste"`
}

// ScriptsOK acknowledges a list; Refuses carries the "slug@version" whose
// archive or signature was refused.
type ScriptsOK struct {
	Version int64    `json:"version"`
	Refuses []string `json:"refuses,omitempty"`
}

// Origins of an execution.
const (
	OrigineHub = "hub"
	OrigineWeb = "web" // local web page
	OrigineSSH = "ssh" // SSH menu
)

// ExecutionLancer asks the box to run a script. A signed script not
// published on this box is downloaded on demand; Local designates a
// script dropped on the box (unsigned, Script.Signature empty). Secrets
// carries the sensitive values, keys = environment variable names
// (VariableParam, VariableIdentifiant): kept in memory only, never
// logged. Connexion: "console:<port>", "ssh:<adresse>",
// "telnet:<adresse>" or "". Destination: see LireDestination.
type ExecutionLancer struct {
	ID            string            `json:"id"` // IDExecutionValide
	Script        ScriptPublie      `json:"script"`
	Local         bool              `json:"local"`
	Params        map[string]string `json:"params"`
	Secrets       map[string]string `json:"secrets,omitempty"`
	Connexion     string            `json:"connexion"`
	Destination   string            `json:"destination"`
	UtilisateurID int64             `json:"utilisateur_id"`
	Origine       string            `json:"origine"`
}

// ExecutionAnnuler stops an execution: SIGTERM, then SIGKILL at 10 s.
type ExecutionAnnuler struct {
	ID string `json:"id"`
}

// Statuses of a step (ExecutionEtat.Statut), read from "@etape N ok|ko".
const (
	StatutEnCours = "encours"
	StatutOK      = "ok"
	StatutKO      = "ko"
)

// ExecutionEtat is the progress of an execution: step N (from 1) of the
// manifest.
type ExecutionEtat struct {
	ID      string `json:"id"`
	Etape   int    `json:"etape"`
	Statut  string `json:"statut"`
	Message string `json:"message"`
}

// ExecutionSortie carries output lines, already masked by the agent.
type ExecutionSortie struct {
	ID     string   `json:"id"`
	Lignes []string `json:"lignes"`
}

// End codes set by the agent (ExecutionFin.Code); a positive or zero code
// is the script's.
const (
	CodeAnnulee    = -1 // execution.annuler or local cancellation
	CodeDureeMax   = -2 // duree_max exceeded
	CodeLancement  = -3 // script missing, signature refused, connection busy…
	CodeInterrompu = -4 // agent stopped during the execution
	// CodeDepotRefuse: a TFTP drop admitted without a known address came from
	// an address other than the device's; this drop is discarded.
	CodeDepotRefuse = -5
)

// ExecutionFin closes an execution.
type ExecutionFin struct {
	ID             string `json:"id"`
	Code           int    `json:"code"`
	DerniereErreur string `json:"derniere_erreur"`
	Debut          int64  `json:"debut"`
	Fin            int64  `json:"fin"`
}

// ExecutionLocale reports an execution started on the box (web page,
// menu), including offline, through the box's queue. Neither secrets nor
// mot_de_passe values in Params; Lignes are the last lines, masked.
type ExecutionLocale struct {
	ID             string            `json:"id"`
	Slug           string            `json:"slug"`
	Version        string            `json:"version"`
	Local          bool              `json:"local"`
	UtilisateurID  int64             `json:"utilisateur_id"`
	Technicien     string            `json:"technicien"`
	Origine        string            `json:"origine"`
	Params         map[string]string `json:"params"`
	Connexion      string            `json:"connexion"`
	Destination    string            `json:"destination"`
	Etapes         []ExecutionEtat   `json:"etapes"`
	Lignes         []string          `json:"lignes"`
	Debut          int64             `json:"debut"`
	Fin            int64             `json:"fin"`
	Code           int               `json:"code"`
	DerniereErreur string            `json:"derniere_erreur"`
}

// ClePublication announces the hub's publication key, sent at each
// connection. A key new to the box is only accepted if SignatureRotation
// signs the relais-cle-v1 payload of (ID, Publique) with SigneePar, an
// already trusted key, or if a technician accepts it on the box.
type ClePublication struct {
	ID                string `json:"id"`       // 16 hex of SHA-256 of the public key
	Publique          string `json:"publique"` // Ed25519, base64
	SignatureRotation string `json:"signature_rotation"`
	SigneePar         string `json:"signee_par"`
}

// ConfianceEtat tells the hub the box's trusted keys, and the announced
// key it refused (awaiting local acceptance), "" otherwise.
type ConfianceEtat struct {
	Cles    []string `json:"cles"`
	Refusee string   `json:"refusee"`
}

// MajAgent asks the box to update itself: package downloaded through
// GET /agent/v1/updates/{id}, verified (SHA256, signature of the
// relais-agent-v1 payload), applied by relais-maj.service.
type MajAgent struct {
	ID        int64  `json:"id"`
	Version   string `json:"version"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	CleID     string `json:"cle_id"`
	Taille    int64  `json:"taille"`
}

// States of an update (MajEtat.Etat).
const (
	MajTelecharge = "telecharge"
	MajApplique   = "applique"
	MajOK         = "ok"
	MajRetour     = "retour" // new version not healthy: previous one reinstalled
	MajErreur     = "erreur"
)

// MajEtat is the progress of an update; Version is the one running after
// the step.
type MajEtat struct {
	ID      int64  `json:"id"`
	Etat    string `json:"etat"`
	Version string `json:"version"`
	Raison  string `json:"raison"`
}

// Lister requests the values of a "source: script" field:
// "run.sh --lister <champ>", 10 s at most.
type Lister struct {
	ID      string `json:"id"`
	Script  string `json:"script"`
	Version string `json:"version"`
	Champ   string `json:"champ"`
}

// Liste answers Lister: one JSON value per line written by the script.
type Liste struct {
	ID      string            `json:"id"`
	Valeurs []json.RawMessage `json:"valeurs"`
	Erreur  string            `json:"erreur"`
}

// Destination of the files dropped by relais_deposer ("Ranger le
// résultat dans"); the file always stays attached to the execution.
const (
	DestinationSite         = "site"         // root of the folder of the box's site
	DestinationBibliotheque = "bibliotheque" // default folder of the library
	prefixeDossier          = "dossier:"     // "dossier:<id>": a specific folder (library or site)
)

// ErrDestination: malformed destination.
var ErrDestination = errors.New("agentproto: destination invalide")

// LireDestination validates a destination: "" (execution only),
// DestinationSite, DestinationBibliotheque or "dossier:<id>"; returns the
// folder's id in the last case, 0 otherwise. The rights are checked by
// the hub at drop time.
func LireDestination(s string) (int64, error) {
	switch s {
	case "", DestinationSite, DestinationBibliotheque:
		return 0, nil
	}
	n, ok := strings.CutPrefix(s, prefixeDossier)
	if !ok || n == "" || strings.TrimLeft(n, "0123456789") != "" {
		return 0, ErrDestination
	}
	id, err := strconv.ParseInt(n, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrDestination
	}
	return id, nil
}

// DestinationDossier returns the destination "dossier:<id>".
func DestinationDossier(id int64) string { return prefixeDossier + strconv.FormatInt(id, 10) }

// Drop of a file produced by a script (POST /agent/v1/depots): body =
// content, EnteteSHA256 = its fingerprint, EnteteNom = file name (UTF-8
// encoded with url.PathEscape).
const (
	TailleMaxDepot    = 64 << 20
	EnteteExecution   = "X-Relais-Execution"
	EnteteNom         = "X-Relais-Nom"
	EnteteDestination = "X-Relais-Destination"
)

var motifIDExecution = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// IDExecutionValide says whether id can name an execution: it becomes
// the instance name of relais-script@<id>.service and of a folder.
func IDExecutionValide(id string) bool { return motifIDExecution.MatchString(id) }

// Fields of a vault credential, passed as variables
// RELAIS_<ID>_<CHAMP>.
const (
	ChampUser   = "USER"
	ChampPass   = "PASS"
	ChampEnable = "ENABLE"
	ChampCleSSH = "CLE_SSH"
	ChampSNMP   = "SNMP"
)

// VariableParam returns the variable of a parameter: RELAIS_PARAM_<ID>.
func VariableParam(id string) string { return "RELAIS_PARAM_" + strings.ToUpper(id) }

// VariableIdentifiant returns the variable of a field of a parameter of
// credential type: RELAIS_<ID>_<CHAMP>.
func VariableIdentifiant(id, champ string) string {
	return "RELAIS_" + strings.ToUpper(id) + "_" + champ
}
