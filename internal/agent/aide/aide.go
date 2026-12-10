// Package aide is the scripts' helper library, on the agent side:
// sessions to the device (console through the port's room, SSH, telnet),
// one per execution, drop of the files produced, and "relais-agent aide
// <command>" called by relais.sh and relais.py (docs/en/scripts.md).
//
// Files: aide.go ("relais-agent aide" command, script side), sessions.go
// (agent service, aide.* operations), invite.go (reading up to the
// prompt, pagination), login.go (identification), console.go, ssh.go,
// telnet.go, depot.go.
//
// Frames of the agent's socket (one JSON line each), after the
// introduction {"op":"aide.<commande>","id":…,"jeton":…,"aide":{…}}:
//
//	script → agent  {"d":"<base64>"}…, then {"fin":true}   (deposer only)
//	agent → script  {"d":"<base64>"}… (standard output), then
//	                {"fin":true,"code":N,"erreur":"…"}
//
// A refused introduction receives {"erreur":"…"} without "fin".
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

// Commands of "relais-agent aide" (docs/en/scripts.md).
var Commandes = []string{"connect", "envoyer", "envoyer-secret", "attendre-invite", "console-login", "break", "deposer", "ip-vers", "fin"}

// Exit codes of "relais-agent aide" (docs/en/scripts.md).
const (
	CodeOK      = 0
	CodeEchec   = 1 // timeout exceeded, credential refused, connection impossible
	CodeUsage   = 2
	CodeJeton   = 3 // token refused or execution finished
	PrefixeOp   = "aide."
	IDDefaut    = "acces" // console-login identifier without argument
	DelaiDefaut = 60      // seconds, attendre-invite
)

// Environment variables read by the command.
const (
	envSocket    = "RELAIS_SOCKET"
	envJeton     = "RELAIS_JETON"
	envExecution = "RELAIS_EXECUTION"
)

// Fields of a credential, RELAIS_<ID>_<CHAMP> (agentproto).
var champsIdentite = []string{"USER", "PASS", "ENABLE", "CLE_SSH"}

// Requete is the body of an aide.* operation: the command's arguments,
// and what never goes as an argument (secret, credential).
type Requete struct {
	Args []string `json:"args,omitempty"`
	// Secret: line of envoyer-secret, read from standard input.
	Secret string `json:"secret,omitempty"`
	// Identite: non-empty fields of RELAIS_<ID>_* (connect, console-login),
	// read from the script's environment.
	Identite map[string]string `json:"identite,omitempty"`
	// Taille: deposer, announced size of the file.
	Taille int64 `json:"taille,omitempty"`
	// Type: deposer --type, configuration (agentproto.TypeDepot*).
	Type string `json:"type,omitempty"`
}

// Trame is a line of the socket: introduction (Op, ID, Jeton, Aide), data
// block (D), end (Fin, Code, Erreur).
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

// tailleBloc: size of deposer's blocks.
const tailleBloc = 512 << 10

// LireTrame reads a JSON line from r (4 MiB at most).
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

// identite reads RELAIS_<ID>_* from the environment.
func identite(id string) map[string]string {
	m := map[string]string{}
	for _, c := range champsIdentite {
		if v := os.Getenv("RELAIS_" + strings.ToUpper(id) + "_" + c); v != "" {
			m[c] = v
		}
	}
	return m
}

// usage returns the command's usage error.
func usage(sortie io.Writer, format string, a ...any) int {
	fmt.Fprintf(sortie, "relais-agent aide : "+format+"\n", a...)
	return CodeUsage
}

// Commande runs "relais-agent aide <args>" for the current script:
// reaches the agent through $RELAIS_SOCKET with $RELAIS_JETON, writes to
// sortie what the agent returns and to erreurs its messages. Returns the
// exit code from docs/en/scripts.md.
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
