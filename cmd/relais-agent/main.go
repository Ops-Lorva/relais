// Commande relais-agent : l'agent du boîtier Relais.
//
//	relais-agent appairer --hub <url> [--code-stdin | --code <code>] [--nom-hote <nom>]
//	relais-agent            (service ; voir service.go)
//	relais-agent ports
//	relais-agent technicien [--liste]
//	relais-agent menu       (shell de connexion du compte tech)
//	relais-agent systeme appliquer   (aide root, relais-systeme.service)
//	relais-agent etiquette [--certificat | --pdf <chemin>]
//	relais-agent cles-ssh <utilisateur>   (AuthorizedKeysCommand de sshd)
//	relais-agent shell-pty [--dossier <home>]   (relais-shell@.service)
//	relais-agent ecran-web [--dossier <tmp>]    (relais-web@.service)
//	relais-agent executer <id>   (relais-script@<id>.service, sous relais-script)
//	relais-agent executions purger [<id>]   (aide root : dossiers de travail des scripts)
//	relais-agent aide <commande> …   (bibliothèque d'aide d'un script)
//	relais-agent maj appliquer   (aide root, relais-maj.service)
//	relais-agent script deposer <zip>   (script local, par la socket)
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
	return fmt.Errorf("commande inconnue %q (aide, appairer, cles-ssh, ecran-web, etiquette, executer, executions, maj, menu, ports, script, shell-pty, systeme, technicien, version)", args[0])
}

// nouveauLien rend l'accès à l'interface WireGuard ; remplacé en test.
var nouveauLien = func() agent.LienWG { return agent.NouveauLienNoyau() }

// entree est le terminal où lire identifiant et PIN, ou le code
// d'appairage (--code-stdin) ; remplacé en test.
var entree = os.Stdin

// envCode porte le code d'appairage, pour ne pas le passer en argument.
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
	// En root, l'état s'écrit sous l'identité du propriétaire du dossier
	// (relais) : agent.json reste lisible par le service, quel que soit
	// l'appelant. Le tunnel est alors monté par le service, qui a
	// CAP_NET_ADMIN, comme après install.sh --reappairer.
	if err := abandonnerPrivileges(dossier); err != nil {
		return err
	}
	ctx, fin := context.WithTimeout(context.Background(), 30*time.Second)
	defer fin()
	return appairerHub(ctx, sortie, dossier, *hub, *code, *nomHote, *httpAutorise || httpAutoriseEnv())
}

// httpAutoriseEnv : RELAIS_INSECURE_HTTP=1 (environnement du service ou de
// la commande) vaut --insecure-http.
func httpAutoriseEnv() bool { return os.Getenv("RELAIS_INSECURE_HTTP") == "1" }

// appairerHub appaire le boîtier au hub avec code, écrit agent.json et
// monte le tunnel ; partagé par la ligne de commande et le service du
// boîtier (page web, menu). Un hub en http:// est refusé sans
// httpAutorise, gardé dans agent.json.
func appairerHub(ctx context.Context, sortie io.Writer, dossier, hub, code, nomHote string, httpAutorise bool) error {
	// L'état doit pouvoir s'écrire avant de consommer le code : un code
	// accepté par le hub mais perdu ici laisserait le boîtier à réappairer
	// avec un nouveau code.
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
	// Les IDs de ports déjà donnés sont gardés d'un appairage à l'autre.
	e := agentclient.EtatDepuisAppairage(rep, privee, ancien.Ports)
	e.HTTPAutorise = httpAutorise
	if err := agentclient.EcrireEtat(cheminEtat(dossier), e); err != nil {
		return err
	}
	fmt.Fprintf(sortie, "Appairé : %s (boîtier %d), hub %s\n", rep.Nom, rep.BoitierID, rep.URLAgent)
	// Le tunnel monte avant de rendre la main ; s'il ne monte pas,
	// l'appairage reste valide et l'agent passe par l'URL de secours.
	if e.Tunnel != nil {
		if err := agent.NouveauTunnel(dossier, nouveauLien(), &e).Appliquer(*e.Tunnel); err != nil {
			fmt.Fprintf(sortie, "Tunnel non monté (%v) : connexion par l'URL de secours %s\n", err, e.URLSecours)
		} else {
			fmt.Fprintf(sortie, "Tunnel %s : %s\n", agent.NomInterface, e.Tunnel.IP)
		}
	}
	return nil
}

// technicien fait entrer un technicien en mode technicien : identifiant,
// puis PIN lu sans écho.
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
	// Aucune adresse : SSH_CONNECTION vient de l'appelant, les essais
	// comptent sous l'origine.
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

// abandonnerPrivileges : lancé en root, le processus prend l'identité du
// propriétaire du dossier d'état (groupes supplémentaires vidés) avant
// tout accès à ses fichiers, pour qu'aucun lien posé dans ce dossier ne
// lui fasse écrire ailleurs en root. Sans root, rien ne change.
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

// lireSansEcho écrit invite sur sortie puis lit une ligne de f sans
// l'afficher quand f est un terminal. L'écho est coupé avant l'invite :
// une saisie tapée dès son affichage ne s'affiche pas.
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

// arch rend l'architecture annoncée au hub : arm64, armv7, amd64…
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
