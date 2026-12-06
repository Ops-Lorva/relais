package agentproto

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Scripts, exécutions, confiance et mise à jour de l'agent (jalon 5).
// Référence : docs/protocole-agent.md, § « Scripts et exécutions »,
// « Confiance » et « Mise à jour » ; contrat des scripts : docs/en/scripts.md.
const (
	// hub → boîtier
	TScripts          = "scripts"
	TExecutionLancer  = "execution.lancer"
	TExecutionAnnuler = "execution.annuler"
	TClePublication   = "cle_publication"
	TMajAgent         = "maj.agent"
	TListerValeurs    = "lister"

	// boîtier → hub
	TScriptsOK       = "scripts.ok"
	TExecutionEtat   = "execution.etat"
	TExecutionSortie = "execution.sortie"
	TExecutionFin    = "execution.fin"
	TExecutionLocale = "execution.locale"
	TConfianceEtat   = "confiance.etat"
	TMajEtat         = "maj.etat"
	TListe           = "liste"
)

// ScriptPublie est un script signé, publié vers ce boîtier. L'archive se
// télécharge par GET /agent/v1/scripts/{slug}/{version} (jeton d'agent) ;
// SHA256 est celle de l'archive zip, Signature (base64) signe la charge
// relais-script-v1 avec la clé CleID.
type ScriptPublie struct {
	Slug      string `json:"slug"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	CleID     string `json:"cle_id"`
	Public    string `json:"public"` // "client" | "technicien"
	Taille    int64  `json:"taille"`
}

// Scripts est la liste complète des scripts publiés vers ce boîtier,
// versionnée comme les réglages : le boîtier répond scripts.ok une fois
// les archives téléchargées et vérifiées.
type Scripts struct {
	Version int64          `json:"version"`
	Liste   []ScriptPublie `json:"liste"`
}

// ScriptsOK acquitte une liste ; Refuses porte les « slug@version » dont
// l'archive ou la signature a été refusée.
type ScriptsOK struct {
	Version int64    `json:"version"`
	Refuses []string `json:"refuses,omitempty"`
}

// Origines d'une exécution.
const (
	OrigineHub = "hub"
	OrigineWeb = "web" // page web locale
	OrigineSSH = "ssh" // menu SSH
)

// ExecutionLancer demande au boîtier d'exécuter un script. Un script signé
// non publié sur ce boîtier est téléchargé à la demande ; Local désigne un
// script déposé sur le boîtier (non signé, Script.Signature vide). Secrets
// porte les valeurs sensibles, clés = noms de variables d'environnement
// (VariableParam, VariableIdentifiant) : gardées en mémoire seulement,
// jamais journalisées. Connexion : "console:<port>", "ssh:<adresse>",
// "telnet:<adresse>" ou "". Destination : voir LireDestination.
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

// ExecutionAnnuler arrête une exécution : SIGTERM, puis SIGKILL à 10 s.
type ExecutionAnnuler struct {
	ID string `json:"id"`
}

// Statuts d'une étape (ExecutionEtat.Statut), lus sur « @etape N ok|ko ».
const (
	StatutEnCours = "encours"
	StatutOK      = "ok"
	StatutKO      = "ko"
)

// ExecutionEtat est l'avancement d'une exécution : étape N (à partir de 1)
// du manifeste.
type ExecutionEtat struct {
	ID      string `json:"id"`
	Etape   int    `json:"etape"`
	Statut  string `json:"statut"`
	Message string `json:"message"`
}

// ExecutionSortie porte des lignes de sortie, déjà masquées par l'agent.
type ExecutionSortie struct {
	ID     string   `json:"id"`
	Lignes []string `json:"lignes"`
}

// Codes de fin posés par l'agent (ExecutionFin.Code) ; un code positif ou
// nul est celui du script.
const (
	CodeAnnulee    = -1 // execution.annuler ou annulation locale
	CodeDureeMax   = -2 // duree_max dépassée
	CodeLancement  = -3 // script absent, signature refusée, connexion occupée…
	CodeInterrompu = -4 // agent arrêté pendant l'exécution
	// CodeDepotRefuse : un dépôt TFTP admis sans adresse connue venait
	// d'une autre adresse que celles de l'équipement ; ce dépôt est écarté.
	CodeDepotRefuse = -5
)

// ExecutionFin clôt une exécution.
type ExecutionFin struct {
	ID             string `json:"id"`
	Code           int    `json:"code"`
	DerniereErreur string `json:"derniere_erreur"`
	Debut          int64  `json:"debut"`
	Fin            int64  `json:"fin"`
}

// ExecutionLocale remonte une exécution lancée sur le boîtier (page web,
// menu), y compris hors ligne, par la file du boîtier. Ni secret ni
// valeur de mot_de_passe dans Params ; Lignes sont les dernières lignes,
// masquées.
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

// ClePublication annonce la clé de publication du hub, envoyée à chaque
// connexion. Une clé nouvelle pour le boîtier n'est acceptée que si
// SignatureRotation signe la charge relais-cle-v1 de (ID, Publique) avec
// SigneePar, clé déjà de confiance, ou si un technicien l'accepte sur le
// boîtier.
type ClePublication struct {
	ID                string `json:"id"`       // 16 hex de SHA-256 de la clé publique
	Publique          string `json:"publique"` // Ed25519, base64
	SignatureRotation string `json:"signature_rotation"`
	SigneePar         string `json:"signee_par"`
}

// ConfianceEtat dit au hub les clés de confiance du boîtier, et la clé
// annoncée qu'il a refusée (en attente d'acceptation locale), "" sinon.
type ConfianceEtat struct {
	Cles    []string `json:"cles"`
	Refusee string   `json:"refusee"`
}

// MajAgent demande au boîtier de se mettre à jour : paquet téléchargé par
// GET /agent/v1/updates/{id}, vérifié (SHA256, signature de la charge
// relais-agent-v1), appliqué par relais-maj.service.
type MajAgent struct {
	ID        int64  `json:"id"`
	Version   string `json:"version"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	CleID     string `json:"cle_id"`
	Taille    int64  `json:"taille"`
}

// États d'une mise à jour (MajEtat.Etat).
const (
	MajTelecharge = "telecharge"
	MajApplique   = "applique"
	MajOK         = "ok"
	MajRetour     = "retour" // nouvelle version pas saine : précédente réinstallée
	MajErreur     = "erreur"
)

// MajEtat est l'avancement d'une mise à jour ; Version est celle qui
// tourne après l'étape.
type MajEtat struct {
	ID      int64  `json:"id"`
	Etat    string `json:"etat"`
	Version string `json:"version"`
	Raison  string `json:"raison"`
}

// Lister demande les valeurs d'un champ « source: script » :
// « run.sh --lister <champ> », 10 s au plus.
type Lister struct {
	ID      string `json:"id"`
	Script  string `json:"script"`
	Version string `json:"version"`
	Champ   string `json:"champ"`
}

// Liste répond à Lister : une valeur JSON par ligne écrite par le script.
type Liste struct {
	ID      string            `json:"id"`
	Valeurs []json.RawMessage `json:"valeurs"`
	Erreur  string            `json:"erreur"`
}

// Destination des fichiers déposés par relais_deposer (« Ranger le
// résultat dans ») ; le fichier reste toujours attaché à l'exécution.
const (
	DestinationSite         = "site"         // racine du dossier du site du boîtier
	DestinationBibliotheque = "bibliotheque" // dossier par défaut de la bibliothèque
	prefixeDossier          = "dossier:"     // "dossier:<id>" : dossier précis (bibliothèque ou site)
)

// ErrDestination : destination mal formée.
var ErrDestination = errors.New("agentproto: destination invalide")

// LireDestination valide une destination : "" (exécution seulement),
// DestinationSite, DestinationBibliotheque ou "dossier:<id>" ; rend l'id
// du dossier dans le dernier cas, 0 sinon. Les droits sont vérifiés par le
// hub au dépôt.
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

// DestinationDossier rend la destination "dossier:<id>".
func DestinationDossier(id int64) string { return prefixeDossier + strconv.FormatInt(id, 10) }

// Dépôt d'un fichier produit par un script (POST /agent/v1/depots) : corps
// = contenu, EnteteSHA256 = son empreinte, EnteteNom = nom du fichier
// (UTF-8 encodé par url.PathEscape).
const (
	TailleMaxDepot    = 64 << 20
	EnteteExecution   = "X-Relais-Execution"
	EnteteNom         = "X-Relais-Nom"
	EnteteDestination = "X-Relais-Destination"
)

var motifIDExecution = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// IDExecutionValide dit si id peut nommer une exécution : il devient le
// nom d'instance de relais-script@<id>.service et d'un dossier.
func IDExecutionValide(id string) bool { return motifIDExecution.MatchString(id) }

// Champs d'un identifiant du coffre, transmis en variables
// RELAIS_<ID>_<CHAMP>.
const (
	ChampUser   = "USER"
	ChampPass   = "PASS"
	ChampEnable = "ENABLE"
	ChampCleSSH = "CLE_SSH"
	ChampSNMP   = "SNMP"
)

// VariableParam rend la variable d'un paramètre : RELAIS_PARAM_<ID>.
func VariableParam(id string) string { return "RELAIS_PARAM_" + strings.ToUpper(id) }

// VariableIdentifiant rend la variable d'un champ d'un paramètre de type
// identifiant : RELAIS_<ID>_<CHAMP>.
func VariableIdentifiant(id, champ string) string {
	return "RELAIS_" + strings.ToUpper(id) + "_" + champ
}
