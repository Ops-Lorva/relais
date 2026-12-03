// Commande relais-agent : l'agent du boîtier Relais.
//
//	relais-agent appairer --hub <url> [--code-stdin | --code <code>] [--nom-hote <nom>]
//	relais-agent            (service ; TFTP :69 et HTTP :8069 hors tunnel)
//	relais-agent ports
//	relais-agent technicien [--liste]
//	relais-agent version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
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
		return servir(dossier)
	}
	switch args[0] {
	case "appairer":
		return appairer(args[1:], sortie, dossier)
	case "ports":
		return ports(sortie, dossier)
	case "technicien":
		return technicien(args[1:], sortie, dossier)
	case "version":
		fmt.Fprintf(sortie, "relais-agent %s (%s)\n", agent.Version, arch())
		return nil
	}
	return fmt.Errorf("commande inconnue %q (appairer, ports, technicien, version)", args[0])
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
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage : relais-agent appairer --hub <url> [--code-stdin] [--nom-hote <nom>]\n\n"+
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
	ancien, _, err := agentclient.LireEtat(cheminEtat(dossier))
	if err != nil {
		return err
	}
	privee, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		return err
	}
	ctx, fin := context.WithTimeout(context.Background(), 30*time.Second)
	defer fin()
	rep, err := agentclient.Appairer(ctx, *hub, agentproto.DemandeAppairage{
		Code: *code, NomHote: *nomHote, CleWGPublique: publique, VersionAgent: agent.Version, Arch: arch(),
	})
	if err != nil {
		return err
	}
	// Les IDs de ports déjà donnés sont gardés d'un appairage à l'autre.
	e := agentclient.EtatDepuisAppairage(rep, privee, ancien.Ports)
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
	mt, err := agent.EntrerTechnicien(dossier, strings.TrimSpace(identifiant), p, origine, time.Now())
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

func servir(dossier string) error {
	e, ok, err := agentclient.LireEtat(cheminEtat(dossier))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("boîtier non appairé (%s absent) : lancer relais-agent appairer --hub <url> --code-stdin", cheminEtat(dossier))
	}
	nomHote, err := os.Hostname()
	if err != nil {
		return err
	}
	ctx, fin := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer fin()

	tun := agent.NouveauTunnel(dossier, nouveauLien(), &e)
	if err := tun.Monter(); err != nil {
		log.Printf("tunnel non monté, connexion par l'URL de secours : %v", err)
	}
	techniciens, err := agent.ChargerTechniciens(dossier)
	if err != nil {
		return err
	}
	file, err := agent.OuvrirSpool(dossier)
	if err != nil {
		return err
	}
	fichiers, err := agent.OuvrirFichiers(dossier, nil, func() string { return urlFichiers(tun.URLs(), tun.Etat()) }, e.Jeton)
	if err != nil {
		return err
	}
	f := agent.NouveauFournisseur(agent.Config{Racine: "/", DossierEtat: dossier, Vitesse: 9600, Tunnel: tun, Fichiers: fichiers}, &e)
	changements := make(chan struct{}, 1)
	signaler := func() {
		select {
		case changements <- struct{}{}:
		default:
		}
	}
	// Fichiers préparés, servis aux équipements hors du tunnel. Un port
	// pris ou refusé n'arrête pas l'agent.
	go func() {
		if err := agent.ServirTFTP(ctx, adresseTFTP, fichiers, filepath.Join(dossier, agent.DossierDepots)); err != nil {
			log.Printf("TFTP %s : %v", adresseTFTP, err)
		}
	}()
	go func() {
		if err := agent.ServirHTTP(ctx, adresseHTTP, fichiers); err != nil {
			log.Printf("HTTP %s : %v", adresseHTTP, err)
		}
	}()
	go f.Surveiller(ctx, changements)
	go tun.Surveiller(ctx, changements)
	c := &agentclient.Client{
		URLAgent:    e.URLAgent,
		Jeton:       e.Jeton,
		URLs:        tun.URLs,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour(nomHote) },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: f,
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(dossier, r) },
		SurConnecte: func(envoyer func(agentproto.Message) error) {
			tun.Reacquitter(envoyer)
			viderFile(file, envoyer)
		},
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel:      func(m agentproto.Message) error { return tun.Gerer(m, c.Envoyer) },
		agentproto.TTechniciens: func(m agentproto.Message) error { return techniciens.Gerer(m, c.Envoyer) },
		agentproto.TFichierPreparer: func(m agentproto.Message) error {
			return fichiers.Gerer(ctx, m, c.Envoyer, signaler)
		},
	}
	// Les entrées en mode technicien écrites par « relais-agent
	// technicien » partent dans les 5 s.
	go func() {
		tic := time.NewTicker(5 * time.Second)
		defer tic.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tic.C:
				viderFile(file, c.Envoyer)
			}
		}
	}()
	log.Printf("relais-agent %s : %s (boîtier %d) vers %s", agent.Version, e.Nom, e.BoitierID, strings.Join(tun.URLs(), ", "))
	return c.Executer(ctx)
}

// Ports où l'agent sert les fichiers préparés aux équipements.
const (
	adresseTFTP = ":69"
	adresseHTTP = ":8069"
)

// urlFichiers rend l'URL /agent/v1 par laquelle télécharger un fichier :
// celle du tunnel s'il est actif, sinon la dernière (secours).
func urlFichiers(urls []string, et *agentproto.EtatTunnel) string {
	if len(urls) == 0 {
		return ""
	}
	if et != nil && et.Actif {
		return urls[0]
	}
	return urls[len(urls)-1]
}

// viderFile envoie la file d'événements ; hub injoignable, elle attend.
func viderFile(file *agent.Spool, envoyer func(agentproto.Message) error) {
	if err := file.Vider(envoyer); err != nil && !errors.Is(err, agentclient.ErrHorsLigne) {
		log.Printf("file d'événements : %v", err)
	}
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
