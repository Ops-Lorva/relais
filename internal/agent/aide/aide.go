// Package aide est la bibliothèque d'aide des scripts, côté agent :
// sessions vers l'équipement (console par la salle du port, SSH, telnet),
// une par exécution, dépôt des fichiers produits, et « relais-agent aide
// <commande> » appelée par relais.sh et relais.py (docs/en/scripts.md).
//
// Fichiers : aide.go (commande « relais-agent aide », côté script),
// sessions.go (service de l'agent, opérations aide.*), invite.go (lecture
// jusqu'à l'invite, pagination), login.go (identification), console.go,
// ssh.go, telnet.go, depot.go.
//
// Trames de la socket de l'agent (une ligne JSON chacune), après la
// présentation {"op":"aide.<commande>","id":…,"jeton":…,"aide":{…}} :
//
//	script → agent  {"d":"<base64>"}…, puis {"fin":true}   (deposer seulement)
//	agent → script  {"d":"<base64>"}… (sortie standard), puis
//	                {"fin":true,"code":N,"erreur":"…"}
//
// Une présentation refusée reçoit {"erreur":"…"} sans « fin ».
package aide

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Commandes de « relais-agent aide » (docs/en/scripts.md).
var Commandes = []string{"connect", "envoyer", "envoyer-secret", "attendre-invite", "console-login", "break", "deposer", "ip-vers", "fin"}

// Codes de sortie de « relais-agent aide » (docs/en/scripts.md).
const (
	CodeOK      = 0
	CodeEchec   = 1 // délai dépassé, identifiant refusé, connexion impossible
	CodeUsage   = 2
	CodeJeton   = 3 // jeton refusé ou exécution finie
	PrefixeOp   = "aide."
	IDDefaut    = "acces" // identifiant de console-login sans argument
	DelaiDefaut = 60      // secondes, attendre-invite
)

// Variables d'environnement lues par la commande.
const (
	envSocket    = "RELAIS_SOCKET"
	envJeton     = "RELAIS_JETON"
	envExecution = "RELAIS_EXECUTION"
)

// Champs d'un identifiant, RELAIS_<ID>_<CHAMP> (agentproto).
var champsIdentite = []string{"USER", "PASS", "ENABLE", "CLE_SSH"}

// Requete est le corps d'une opération aide.* : arguments de la commande,
// et ce qui ne passe jamais en argument (secret, identifiant).
type Requete struct {
	Args []string `json:"args,omitempty"`
	// Secret : ligne d'envoyer-secret, lue sur l'entrée standard.
	Secret string `json:"secret,omitempty"`
	// Identite : champs non vides de RELAIS_<ID>_* (connect,
	// console-login), lus dans l'environnement du script.
	Identite map[string]string `json:"identite,omitempty"`
	// Taille : deposer, taille annoncée du fichier.
	Taille int64 `json:"taille,omitempty"`
	// Type : deposer --type, configuration (agentproto.TypeDepot*).
	Type string `json:"type,omitempty"`
}

// Trame est une ligne de la socket : présentation (Op, ID, Jeton, Aide),
// bloc de données (D), fin (Fin, Code, Erreur).
type Trame struct {
	Op     string   `json:"op,omitempty"`
	ID     string   `json:"id,omitempty"`
	Jeton  string   `json:"jeton,omitempty"`
	Aide   *Requete `json:"aide,omitempty"`
	D      []byte   `json:"d,omitempty"`
	Fin    bool     `json:"fin,omitempty"`
	Code   int      `json:"code,omitempty"`
	Erreur string   `json:"erreur,omitempty"`
}

// tailleBloc : taille des blocs de deposer.
const tailleBloc = 512 << 10

// LireTrame lit une ligne JSON de r (4 Mio au plus).
func LireTrame(r *bufio.Reader, v any) error {
	var b []byte
	for {
		l, estPrefixe, err := r.ReadLine()
		if err != nil {
			return err
		}
		b = append(b, l...)
		if len(b) > 4<<20 {
			return errors.New("trame trop longue")
		}
		if !estPrefixe {
			return json.Unmarshal(b, v)
		}
	}
}

var motifID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)

// identite lit RELAIS_<ID>_* dans l'environnement.
func identite(id string) map[string]string {
	m := map[string]string{}
	for _, c := range champsIdentite {
		if v := os.Getenv("RELAIS_" + strings.ToUpper(id) + "_" + c); v != "" {
			m[c] = v
		}
	}
	return m
}

// usage rend l'erreur d'usage de la commande.
func usage(sortie io.Writer, format string, a ...any) int {
	fmt.Fprintf(sortie, "relais-agent aide : "+format+"\n", a...)
	return CodeUsage
}

// Commande exécute « relais-agent aide <args> » pour le script en cours :
// joint l'agent par $RELAIS_SOCKET avec $RELAIS_JETON, écrit sur sortie
// ce que l'agent rend et sur erreurs ses messages. Rend le code de sortie
// de docs/en/scripts.md.
func Commande(args []string, entree io.Reader, sortie, erreurs io.Writer) int {
	if len(args) == 0 {
		return usage(erreurs, "commande attendue (%s)", strings.Join(Commandes, ", "))
	}
	cmd, args := args[0], args[1:]
	q := Requete{Args: args}
	var fichier *os.File
	nArgs := func(min, max int) bool { return len(args) >= min && len(args) <= max }
	switch cmd {
	case "connect", "console-login":
		if !nArgs(0, 1) {
			return usage(erreurs, "%s [ID]", cmd)
		}
		id := ""
		if len(args) == 1 {
			id = args[0]
		} else if cmd == "console-login" {
			id = IDDefaut
		}
		if id != "" {
			if !motifID.MatchString(id) {
				return usage(erreurs, "identifiant %q invalide", id)
			}
			q.Args = []string{id}
			q.Identite = identite(id)
		}
	case "envoyer":
		if !nArgs(1, 1) {
			return usage(erreurs, "envoyer LIGNE")
		}
		if strings.ContainsAny(args[0], "\r\n") {
			return usage(erreurs, "envoyer : une seule ligne")
		}
	case "envoyer-secret":
		if !nArgs(0, 0) {
			return usage(erreurs, "envoyer-secret (ligne lue sur l'entrée standard, jamais en argument)")
		}
		l, err := bufio.NewReaderSize(entree, 64<<10).ReadString('\n')
		if err != nil && (err != io.EOF || l == "") {
			return usage(erreurs, "envoyer-secret : ligne attendue sur l'entrée standard")
		}
		q.Secret = strings.TrimRight(l, "\r\n")
		if strings.ContainsAny(q.Secret, "\r\n") {
			return usage(erreurs, "envoyer-secret : une seule ligne")
		}
	case "attendre-invite":
		if !nArgs(0, 2) {
			return usage(erreurs, "attendre-invite [MOTIF] [DÉLAI]")
		}
		if len(args) == 2 {
			if n, err := strconv.Atoi(args[1]); err != nil || n <= 0 || n > 4*3600 {
				return usage(erreurs, "délai %q invalide (secondes, 1 à 14400)", args[1])
			}
		}
		if len(args) >= 1 && args[0] != "" {
			if _, err := regexp.Compile(args[0]); err != nil {
				return usage(erreurs, "motif %q invalide : %v", args[0], err)
			}
		}
	case "break", "fin":
		if !nArgs(0, 0) {
			return usage(erreurs, "%s sans argument", cmd)
		}
	case "ip-vers":
		if !nArgs(1, 1) {
			return usage(erreurs, "ip-vers ADRESSE")
		}
	case "deposer":
		if len(args) > 0 && args[0] == "--type" {
			if len(args) < 2 || !agentproto.TypeDepotValide(args[1]) {
				return usage(erreurs, "deposer --type running|startup|autre FICHIER [NOM]")
			}
			q.Type, args = args[1], args[2:]
		}
		if !nArgs(1, 2) {
			return usage(erreurs, "deposer [--type running|startup|autre] FICHIER [NOM]")
		}
		nom := filepath.Base(args[0])
		if len(args) == 2 {
			nom = args[1]
		}
		if err := ValiderNom(nom); err != nil {
			return usage(erreurs, "deposer : %v", err)
		}
		f, err := os.Open(args[0])
		if err != nil {
			fmt.Fprintf(erreurs, "relais-agent aide : deposer : %v\n", err)
			return CodeEchec
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			fmt.Fprintf(erreurs, "relais-agent aide : deposer : %s n'est pas un fichier\n", args[0])
			return CodeEchec
		}
		if st.Size() > TailleMax {
			fmt.Fprintf(erreurs, "relais-agent aide : deposer : %s dépasse %d Mio\n", args[0], TailleMax>>20)
			return CodeEchec
		}
		fichier, q.Taille, q.Args = f, st.Size(), []string{nom}
	default:
		return usage(erreurs, "commande %q inconnue (%s)", cmd, strings.Join(Commandes, ", "))
	}

	socket, jeton := os.Getenv(envSocket), os.Getenv(envJeton)
	if socket == "" || jeton == "" {
		fmt.Fprintf(erreurs, "relais-agent aide : hors d'une exécution Relais (%s ou %s absent)\n", envSocket, envJeton)
		return CodeJeton
	}
	c, err := net.DialTimeout("unix", socket, 10*time.Second)
	if err != nil {
		fmt.Fprintf(erreurs, "relais-agent aide : agent injoignable : %v\n", err)
		return CodeJeton
	}
	defer c.Close()
	enc := json.NewEncoder(c)
	if err := enc.Encode(Trame{Op: PrefixeOp + cmd, ID: os.Getenv(envExecution), Jeton: jeton, Aide: &q}); err != nil {
		fmt.Fprintf(erreurs, "relais-agent aide : %v\n", err)
		return CodeJeton
	}
	q.Secret, q.Identite = "", nil
	if fichier != nil {
		b := make([]byte, tailleBloc)
		for {
			n, err := fichier.Read(b)
			if n > 0 {
				if err := enc.Encode(Trame{D: b[:n]}); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		enc.Encode(Trame{Fin: true})
	}
	r := bufio.NewReaderSize(c, 64<<10)
	for {
		var t Trame
		if err := LireTrame(r, &t); err != nil {
			fmt.Fprintf(erreurs, "relais-agent aide : agent perdu : %v\n", err)
			return CodeEchec
		}
		switch {
		case t.Fin:
			if t.Erreur != "" {
				fmt.Fprintln(erreurs, t.Erreur)
			}
			return t.Code
		case t.Erreur != "":
			fmt.Fprintf(erreurs, "relais-agent aide : %s\n", t.Erreur)
			return CodeJeton
		case len(t.D) > 0:
			sortie.Write(t.D)
		}
	}
}
