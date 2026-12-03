// Commande relais-agent : l'agent du boîtier Relais.
//
//	relais-agent appairer --hub <url> --code <code> [--nom-hote <nom>]
//	relais-agent            (service)
//	relais-agent ports
//	relais-agent version
package main

import (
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
	"syscall"
	"text/tabwriter"
	"time"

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
	case "version":
		fmt.Fprintf(sortie, "relais-agent %s (%s)\n", agent.Version, arch())
		return nil
	}
	return fmt.Errorf("commande inconnue %q (appairer, ports, version)", args[0])
}

func cheminEtat(dossier string) string { return filepath.Join(dossier, "agent.json") }

func appairer(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("appairer", flag.ContinueOnError)
	fs.SetOutput(sortie)
	hub := fs.String("hub", "", "URL du hub (https://…)")
	code := fs.String("code", "", "code d'appairage (XXXX-XXXX)")
	nomHote := fs.String("nom-hote", "", "nom d'hôte annoncé (par défaut celui du système)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *hub == "" || *code == "" {
		return errors.New("appairer : --hub et --code sont obligatoires")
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
	e := agentclient.EtatLocal{
		BoitierID: rep.BoitierID, Nom: rep.Nom, URLAgent: rep.URLAgent, Jeton: rep.JetonAgent,
		CleWGPrivee: privee, Ports: ancien.Ports,
	}
	if err := agentclient.EcrireEtat(cheminEtat(dossier), e); err != nil {
		return err
	}
	fmt.Fprintf(sortie, "Appairé : %s (boîtier %d), hub %s\n", rep.Nom, rep.BoitierID, rep.URLAgent)
	return nil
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
		return fmt.Errorf("boîtier non appairé (%s absent) : lancer relais-agent appairer --hub <url> --code <code>", cheminEtat(dossier))
	}
	nomHote, err := os.Hostname()
	if err != nil {
		return err
	}
	ctx, fin := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer fin()

	f := agent.NouveauFournisseur(agent.Config{Racine: "/", DossierEtat: dossier, Vitesse: 9600}, &e)
	changements := make(chan struct{}, 1)
	go f.Surveiller(ctx, changements)
	c := &agentclient.Client{
		URLAgent:    e.URLAgent,
		Jeton:       e.Jeton,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour(nomHote) },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: f,
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(dossier, r) },
	}
	log.Printf("relais-agent %s : %s (boîtier %d) vers %s", agent.Version, e.Nom, e.BoitierID, e.URLAgent)
	return c.Executer(ctx)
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
