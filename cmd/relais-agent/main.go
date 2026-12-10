// Command relais-agent: the agent of the Relais box.
//
//	relais-agent appairer --hub <url> [--code-stdin | --code <code>] [--nom-hote <name>]
//	relais-agent            (service; see service.go)
//	relais-agent lite       (service of a lite agent on a shared host; see lite.go)
//	relais-agent ports
//	relais-agent technicien [--liste]
//	relais-agent menu       (login shell of the tech account)
//	relais-agent systeme appliquer   (root helper, relais-systeme.service)
//	relais-agent etiquette [--certificat | --pdf <path>]
//	relais-agent cles-ssh <user>   (sshd's AuthorizedKeysCommand)
//	relais-agent shell-pty [--dossier <home>]   (relais-shell@.service)
//	relais-agent ecran-web [--dossier <tmp>]    (relais-web@.service)
//	relais-agent executer <id>   (relais-script@<id>.service, as relais-script)
//	relais-agent executions purger [<id>]   (root helper: scripts' working folders)
//	relais-agent aide <command> …   (helper library of a script)
//	relais-agent maj appliquer   (root helper, relais-maj.service)
//	relais-agent script deposer <zip>   (local script, through the socket)
//	relais-agent version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func main() {
	dossier := os.Getenv("RELAIS_AGENT_STATE_DIR")
	if dossier == "" {
		dossier = "/var/lib/relais"
	}
	if err := lancer(os.Args[1:], os.Stdout, dossier); err != nil {
		fmt.Fprintln(os.Stderr, "relais-agent :", err)
		os.Exit(1)
	}
}

func lancer(args []string, sortie io.Writer, dossier string) error {
	if len(args) == 0 {
		ctx, fin := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer fin()
		return servir(ctx, dossier)
	}
	switch args[0] {
	case "lite":
		ctx, fin := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer fin()
		return serveLite(ctx, dossier)
	case "appairer":
		return appairer(args[1:], sortie, dossier)
	case "ports":
		return ports(sortie, dossier)
	case "technicien":
		return technicien(args[1:], sortie, dossier)
	case "menu":
		return menu(args[1:], sortie, dossier)
	case "systeme":
		return commandeSysteme(args[1:], sortie, dossier)
	case "etiquette":
		return etiquette(args[1:], sortie, dossier)
	case "cles-ssh":
		return clesSSH(args[1:], sortie, dossier)
	case "shell-pty":
		return shellPTY(args[1:], sortie, dossier)
	case "ecran-web":
		return ecranWeb(args[1:], sortie, dossier)
	case "executer":
		return executer(args[1:], sortie, dossier)
	case "executions":
		return commandeExecutions(args[1:], sortie, dossier)
	case "aide":
		return commandeAide(args[1:], sortie, dossier)
	case "maj":
		return commandeMaj(args[1:], sortie, dossier)
	case "script":
		return commandeScript(args[1:], sortie, dossier)
	case "version":
		fmt.Fprintf(sortie, "relais-agent %s (%s)\n", agent.Version, arch())
		return nil
	}
	return fmt.Errorf("commande inconnue %q (aide, appairer, cles-ssh, ecran-web, etiquette, executer, executions, lite, maj, menu, ports, script, shell-pty, systeme, technicien, version)", args[0])
}

// nouveauLien returns access to the WireGuard interface; replaced in tests.
var nouveauLien = func() agent.LienWG { return agent.NouveauLienNoyau() }

// entree is the terminal from which to read identifier and PIN, or the
// pairing code (--code-stdin); replaced in tests.
var entree = os.Stdin

// envCode carries the pairing code, so as not to pass it as an argument.
const envCode = "RELAIS_PAIRING_CODE"

func cheminEtat(dossier string) string { return filepath.Join(dossier, "agent.json") }

func appairer(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("appairer", flag.ContinueOnError)
	fs.SetOutput(sortie)
	hub := fs.String("hub", "", "URL du hub (https://…)")
	code := fs.String("code", "", "code d'appairage (XXXX-XXXX) ; visible dans ps, préférer --code-stdin ou "+envCode)
	codeStdin := fs.Bool("code-stdin", false, "lire le code d'appairage sur la première ligne de l'entrée standard")
	nomHote := fs.String("nom-hote", "", "nom d'hôte annoncé (par défaut celui du système)")
	httpAutorise := fs.Bool("insecure-http", false, "accepter un hub en http:// (banc d'essai : code et jeton passent en clair)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage : relais-agent appairer --hub <url> [--code-stdin] [--nom-hote <nom>] [--insecure-http]\n\n"+
			"Le code d'appairage est lu, dans l'ordre, dans --code, la variable %s,\n"+
			"ou l'entrée standard (--code-stdin). Attention : --code est visible de tous\n"+
			"les utilisateurs du boîtier (ps, /proc) pendant l'appairage.\n\n", envCode)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *code == "" {
		*code = os.Getenv(envCode)
	}
	if *code == "" && *codeStdin {
		ligne, err := bufio.NewReader(entree).ReadString('\n')
		if err != nil && ligne == "" && !errors.Is(err, io.EOF) {
			return err
		}
		*code = strings.TrimSpace(ligne)
	}
	if *hub == "" || *code == "" {
		return fmt.Errorf("appairer : --hub et le code (--code-stdin, %s ou --code) sont obligatoires", envCode)
	}
	if *nomHote == "" {
		h, err := os.Hostname()
		if err != nil {
			return err
		}
		*nomHote = h
	}
	// As root, the state is written under the identity of the folder's owner
	// (relais): agent.json stays readable by the service, whoever the caller
	// is. The tunnel is then brought up by the service, which has
	// CAP_NET_ADMIN, as after install.sh --reappairer.
	if err := abandonnerPrivileges(dossier); err != nil {
		return err
	}
	ctx, fin := context.WithTimeout(context.Background(), 30*time.Second)
	defer fin()
	// install-lite.sh wrote "mode": "lite": no WireGuard key, no tunnel.
	if inst, err := agent.LireInstallation(cheminInstallation); err == nil && inst.Lite() {
		return pairLite(ctx, sortie, dossier, *hub, *code, *nomHote, *httpAutorise || httpAutoriseEnv())
	}
	return appairerHub(ctx, sortie, dossier, *hub, *code, *nomHote, *httpAutorise || httpAutoriseEnv())
}

// httpAutoriseEnv: RELAIS_INSECURE_HTTP=1 (environment of the service or
// of the command) is equivalent to --insecure-http.
func httpAutoriseEnv() bool { return os.Getenv("RELAIS_INSECURE_HTTP") == "1" }

// appairerHub pairs the box with the hub using code, writes agent.json
// and brings up the tunnel; shared by the command line and the box's
// service (web page, menu). A hub over http:// is refused without
// httpAutorise, kept in agent.json.
func appairerHub(ctx context.Context, sortie io.Writer, dossier, hub, code, nomHote string, httpAutorise bool) error {
	// The state must be writable before consuming the code: a code accepted
	// by the hub but lost here would leave the box to be re-paired with a
	// new code.
	if err := agentclient.VerifierEcriture(dossier); err != nil {
		return fmt.Errorf("appairer : impossible d'écrire l'état dans %s (%v) ; lancer avec sudo, ou corriger le propriétaire et les droits du dossier, le code n'a pas été utilisé", dossier, err)
	}
	ancien, _, err := agentclient.LireEtat(cheminEtat(dossier))
	if err != nil {
		return err
	}
	privee, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		return err
	}
	httpAutorise = httpAutorise || ancien.HTTPAutorise
	rep, err := agentclient.Appairer(ctx, hub, httpAutorise, agentproto.DemandeAppairage{
		Code: code, NomHote: nomHote, CleWGPublique: publique, VersionAgent: agent.Version, Arch: arch(),
	})
	if err != nil {
		return err
	}
	// Port IDs already assigned are kept from one pairing to the next.
	e := agentclient.EtatDepuisAppairage(rep, privee, ancien.Ports)
	e.HTTPAutorise = httpAutorise
	if err := agentclient.EcrireEtat(cheminEtat(dossier), e); err != nil {
		return err
	}
	fmt.Fprintf(sortie, "Appairé : %s (boîtier %d), hub %s\n", rep.Nom, rep.BoitierID, rep.URLAgent)
	// The tunnel comes up before returning; if it does not come up, the
	// pairing stays valid and the agent goes through the fallback URL.
	if e.Tunnel != nil {
		if err := agent.NouveauTunnel(dossier, nouveauLien(), &e).Appliquer(*e.Tunnel); err != nil {
			fmt.Fprintf(sortie, "Tunnel non monté (%v) : connexion par l'URL de secours %s\n", err, e.URLSecours)
		} else {
			fmt.Fprintf(sortie, "Tunnel %s : %s\n", agent.NomInterface, e.Tunnel.IP)
		}
	}
	return nil
}

// technicien puts a technician into technician mode: identifier, then
// PIN read without echo.
func technicien(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("technicien", flag.ContinueOnError)
	fs.SetOutput(sortie)
	liste := fs.Bool("liste", false, "afficher les identifiants et noms reçus du hub")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := abandonnerPrivileges(dossier); err != nil {
		return err
	}
	if *liste {
		tt, err := agent.ChargerTechniciens(dossier)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(sortie, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "IDENTIFIANT\tNOM")
		for _, t := range tt.Liste() {
			fmt.Fprintf(w, "%s\t%s\n", t.Identifiant, t.Nom)
		}
		return w.Flush()
	}

	lecteur := bufio.NewReader(entree)
	fmt.Fprint(sortie, "Identifiant : ")
	identifiant, err := lecteur.ReadString('\n')
	if err != nil && identifiant == "" {
		return err
	}
	p, err := lireSansEcho(entree, lecteur, sortie, "PIN : ")
	fmt.Fprintln(sortie)
	if err != nil {
		return err
	}
	origine := "local"
	if os.Getenv("SSH_CONNECTION") != "" {
		origine = "ssh"
	}
	// No address: SSH_CONNECTION comes from the caller, attempts count
	// under the origin.
	mt, err := agent.EntrerTechnicien(dossier, strings.TrimSpace(identifiant), p, origine, "", time.Now())
	if err != nil {
		return err
	}
	if mt.Action != "entree" {
		return errors.New("refusé")
	}
	fmt.Fprintf(sortie, "Mode technicien : %s\n", mt.Nom)
	return nil
}

// abandonnerPrivileges: started as root, the process takes the identity
// of the state folder's owner (supplementary groups cleared) before any
// access to its files, so that no link placed in that folder can make it
// write elsewhere as root. Without root, nothing changes.
func abandonnerPrivileges(dossier string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Lstat(dossier, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("%s n'est pas un dossier", dossier)
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		return err
	}
	if err := syscall.Setgid(int(st.Gid)); err != nil {
		return err
	}
	if err := syscall.Setuid(int(st.Uid)); err != nil {
		return err
	}
	if os.Geteuid() != int(st.Uid) || os.Getegid() != int(st.Gid) {
		return errors.New("abandon des privilèges incomplet")
	}
	return nil
}

// lireSansEcho writes invite to sortie then reads a line from f without
// displaying it when f is a terminal. Echo is turned off before the
// prompt: input typed as soon as it is displayed is not shown.
func lireSansEcho(f *os.File, lecteur *bufio.Reader, sortie io.Writer, invite string) (string, error) {
	fd := int(f.Fd())
	if avant, err := unix.IoctlGetTermios(fd, unix.TCGETS); err == nil {
		sans := *avant
		sans.Lflag &^= unix.ECHO
		sans.Lflag |= unix.ECHONL
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &sans); err != nil {
			return "", err
		}
		defer unix.IoctlSetTermios(fd, unix.TCSETS, avant)
	}
	fmt.Fprint(sortie, invite)
	ligne, err := lecteur.ReadString('\n')
	if err != nil && ligne == "" {
		return "", err
	}
	return strings.TrimRight(ligne, "\r\n"), nil
}

func ports(sortie io.Writer, dossier string) error {
	e, _, err := agentclient.LireEtat(cheminEtat(dossier))
	if err != nil {
		return err
	}
	detectes, err := agent.DetecterPorts("/")
	if err != nil {
		return err
	}
	if len(detectes) == 0 {
		fmt.Fprintln(sortie, "Aucun port série.")
		return nil
	}
	ids := agent.AttribuerIDs(detectes, e.Ports)
	w := tabwriter.NewWriter(sortie, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tADAPTATEUR\tSÉRIE\tCHEMIN\tCLÉ")
	for _, p := range detectes {
		id := ids[p.Cle]
		if _, connu := e.Ports[p.Cle]; !connu {
			id += " (nouveau)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", id, p.Nom, p.Serie, p.Chemin, p.Cle)
	}
	return w.Flush()
}

// arch returns the architecture announced to the hub: arm64, armv7, amd64…
func arch() string {
	if runtime.GOARCH != "arm" {
		return runtime.GOARCH
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "GOARM" {
				return "armv" + s.Value
			}
		}
	}
	return "arm"
}
