package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/distant"
	"github.com/Ops-Lorva/relais/internal/agent/ecran"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Lite service settings, replaced in tests.
var (
	// liteSocketShell is the relais-shell.socket of the lite package.
	liteSocketShell = agent.SocketShell
	// liteSocketWeb serves the web screen only if it exists and chromium
	// and Xvnc are already installed: nothing is ever installed.
	liteSocketWeb = ecran.Socket
	// liteLookPath finds the tools' programs for the capabilities.
	liteLookPath = exec.LookPath
)

// liteRefusedMessages are the hub orders a lite agent answers with
// agentproto.ErrLiteRefused instead of ignoring them, so that the hub
// knows they were not applied. reglages goes through SurReglages, tunnel
// is acknowledged (ackTunnel).
var liteRefusedMessages = []string{
	agentproto.TTechniciens, agentproto.TFichierPreparer,
	agentproto.TProfils, agentproto.TProfilActiver, agentproto.TProfilConfirmer, agentproto.TClesSSH,
	agentproto.TScripts, agentproto.TExecutionLancer, agentproto.TExecutionAnnuler, agentproto.TClePublication,
	agentproto.TMajAgent, agentproto.TListerValeurs, agentproto.TOperation, agentproto.TOperationAnnuler,
}

// serveLite is the service of a lite agent ("relais-agent lite",
// relais-agent-lite.service), on a server that already has another job.
// It only builds what changes nothing on its host: the hub connection
// over HTTPS (no WireGuard interface), the shell and tcp streams, the
// network tools and the neighbours. No network profile, Wi‑Fi, settings,
// firewall, technicians, SSH keys, local web page or socket, TFTP or
// HTTP server, scripts, operations or update; no root helper is ever
// asked anything.
func serveLite(ctx context.Context, dir string) error {
	if os.Geteuid() == 0 {
		return errors.New("lite: refusing to run as root (relais-agent-lite.service runs it as relais)")
	}
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	cfg := agent.Config{Racine: "/", Lite: true, SocketShell: liteSocketShell,
		ServeursDNS: func() []string { return outils.ServeursDNS(dir) }}
	if _, err := os.Stat(liteSocketWeb); err == nil && ecran.Disponible() {
		cfg.SocketWeb = liteSocketWeb
	}
	cfg.Capabilities = agent.LiteCapabilities(cfg, liteLookPath)
	tools := outils.NewLite(dir, executeur)
	agent.NeighboursOnDefaultRoute("/")

	waiting := false
	for {
		e, ok, err := agentclient.LireEtat(cheminEtat(dir))
		if err != nil {
			return err
		}
		if !ok {
			if !waiting {
				log.Printf("relais-agent %s (lite): not paired, waiting (install-lite.sh, relais-agent appairer)", agent.Version)
				waiting = true
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(periodeAppairage):
			}
			continue
		}
		waiting = false
		err = connectLite(ctx, dir, hostname, cfg, tools, e)
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, agentclient.ErrRevoque) {
			return err
		}
		log.Printf("box revoked by the hub: not provisioned")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(periodeAppairage):
		}
	}
}

// connectLite holds the hub connection of the paired lite box e until the
// end of ctx or revocation.
func connectLite(ctx context.Context, dir, hostname string, cfg agent.Config, tools outils.Outils, e agentclient.EtatLocal) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A tunnel configuration left by an earlier full install is ignored:
	// lite never brings up an interface.
	e.Tunnel = nil
	e.HTTPAutorise = e.HTTPAutorise || httpAutoriseEnv()
	urls := func() []string { return liteURLs(e) }
	urlHub := func() string {
		if l := urls(); len(l) > 0 {
			return l[0]
		}
		return ""
	}
	if len(urls()) == 0 {
		log.Printf("hub URL %s refused: https:// expected (RELAIS_INSECURE_HTTP=1 or pairing with --insecure-http for a test bench)",
			e.URLSecours)
	}
	f := agent.NouveauFournisseur(cfg, &e)
	changes := make(chan struct{}, 1)
	c := &agentclient.Client{
		URLAgent:    e.URLAgent,
		Jeton:       e.Jeton,
		CheminEtat:  cheminEtat(dir),
		URLs:        urls,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour(hostname) },
		Etat:        f.Etat,
		Changements: changes,
		Fournisseur: f,
		// reglages.ok would tell the hub the settings are applied.
		SurReglages: func(agentproto.Reglages) error { return agentproto.ErrLiteRefused },
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel: func(m agentproto.Message) error { return ackTunnel(m, c.Envoyer) },
	}
	for _, t := range liteRefusedMessages {
		c.Gestionnaires[t] = func(agentproto.Message) error { return agentproto.ErrLiteRefused }
	}
	// Tools started from the hub (outil.*), captures dropped at the hub.
	distant.Brancher(c, tools, nil, urlHub)
	log.Printf("relais-agent %s (lite): %s (box %d) to %s", agent.Version, e.Nom, e.BoitierID, strings.Join(urls(), ", "))
	return c.Executer(ctx)
}

// liteURLs returns the hub URL of a lite box: the public one, never the
// tunnel's; none if it is http:// without the explicit option.
func liteURLs(e agentclient.EtatLocal) []string {
	u := e.URLSecours
	if u == "" {
		u = e.URLAgent
	}
	if u == "" || !agentclient.URLHubPermise(u, e.HTTPAutorise) {
		return nil
	}
	return []string{u}
}

// ackTunnel acknowledges a tunnel configuration without applying it, so
// that an older hub's renumbering is not left waiting for this box.
func ackTunnel(m agentproto.Message, send func(agentproto.Message) error) error {
	var t agentproto.Tunnel
	if err := m.Lire(&t); err != nil {
		return err
	}
	ok, err := agentproto.Nouveau(agentproto.TTunnelOK, agentproto.TunnelOK{Version: t.Version, IP: t.IP})
	if err != nil {
		return err
	}
	return send(ok)
}

// pairLite pairs a lite box: no WireGuard key is generated or sent, the
// mode is announced, and a tunnel offered by the hub is not kept.
func pairLite(ctx context.Context, out io.Writer, dir, hub, code, hostname string, httpAllowed bool) error {
	if err := agentclient.VerifierEcriture(dir); err != nil {
		return fmt.Errorf("pair: cannot write the state in %s (%v); the code was not used", dir, err)
	}
	old, _, err := agentclient.LireEtat(cheminEtat(dir))
	if err != nil {
		return err
	}
	httpAllowed = httpAllowed || old.HTTPAutorise
	rep, err := agentclient.Appairer(ctx, hub, httpAllowed, agentproto.DemandeAppairage{
		Code: code, NomHote: hostname, VersionAgent: agent.Version, Arch: arch(), Mode: agentproto.ModeLite,
	})
	if err != nil {
		return err
	}
	e := agentclient.EtatDepuisAppairage(rep, "", nil)
	e.Tunnel = nil
	if e.URLSecours == "" {
		e.URLSecours = rep.URLAgent
	}
	e.HTTPAutorise = httpAllowed
	if err := agentclient.EcrireEtat(cheminEtat(dir), e); err != nil {
		return err
	}
	fmt.Fprintf(out, "Paired (lite): %s (box %d), hub %s\n", rep.Nom, rep.BoitierID, e.URLSecours)
	return nil
}
