package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/distant"
	"github.com/Ops-Lorva/relais/internal/agent/ecran"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/maj"
	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agent/web"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Service settings, replaced in tests.
var (
	// executeur runs nmcli, tshark, nmap… for the box's components.
	executeur systeme.Executeur = systeme.ExecuteurSysteme{}
	// cheminSocket is the local API (web page, SSH menu).
	cheminSocket = local.CheminSocket
	// cheminSocketScripts and dossierExecutions serve the executor and the
	// scripts' helper (relais-script).
	cheminSocketScripts = scripts.CheminSocket
	dossierExecutions   = scripts.DossierExecutions
	// cheminInstallation carries the values from install.sh.
	cheminInstallation = agent.CheminInstallation
	// Ports on which the agent serves the files prepared for devices.
	adresseTFTP = ":69"
	adresseHTTP = ":8069"
	// periodeAppairage: when unpaired, interval between two reads of
	// agent.json (pairing through the web page, the menu or the command
	// line).
	periodeAppairage = 5 * time.Second
)

// interfaceWifi carries the management Wi‑Fi, served separately by the
// local web page.
const interfaceWifi = nm.InterfaceWifi

// boitier assembles the box's components, paired or not.
type boitier struct {
	dossier, nomHote string
	inst             agent.Installation
	file             *agent.Spool
	profils          *agent.Profils
	wifi             *agent.Wifi
	cles             *agent.Cles
	techniciens      *agent.Techniciens
	outils           outils.Outils
	scripts          scripts.Moteur
	operations       *operations.Service
	fenetres         *fenetres.Fenetres // TFTP drops expected by the executions
	changements      chan struct{}
	reglages         *appliqueur // hub settings, one at a time
	application      sync.Mutex  // one application of the settings at a time
	wifiSansCarte    bool        // last hub Wi‑Fi without an interface (under application)

	mu          sync.Mutex
	fournisseur *agent.Fournisseur
	client      *agentclient.Client
	tunnel      *agent.Tunnel
	etat        agentclient.EtatLocal // pairing in progress, zero otherwise
}

// servir is the box's service. When unpaired, it holds the web page, the
// local socket, the management Wi‑Fi and the installation settings, and
// waits for a pairing; when paired, it connects to the hub. A revoked box
// (agentclient.ErrRevoque) goes back to waiting for a pairing.
func servir(ctx context.Context, dossier string) error {
	nomHote, err := os.Hostname()
	if err != nil {
		return err
	}
	b := &boitier{dossier: dossier, nomHote: nomHote, changements: make(chan struct{}, 1), fenetres: fenetres.Nouvelles()}
	b.reglages = nouvelAppliqueur(b.appliquerReglages)
	b.inst, err = agent.LireInstallation(cheminInstallation)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("installation (%s) : %v", cheminInstallation, err)
	}
	// A lite host (install-lite.sh) carries another service: the full agent
	// would take over its network, firewall, sshd and settings.
	if b.inst.Lite() {
		return fmt.Errorf("%s says mode lite: the full service does not run on this host (relais-agent lite)", cheminInstallation)
	}
	if b.file, err = agent.OuvrirSpool(dossier); err != nil {
		return err
	}
	if b.techniciens, err = agent.ChargerTechniciens(dossier); err != nil {
		return err
	}
	if b.cles, err = agent.ChargerCles(dossier); err != nil {
		return err
	}
	reseau := nm.Nmcli(executeur)
	b.profils = agent.NouveauxProfils(dossier, reseau, b.envoyerOuGarder)
	b.wifi = agent.NouveauWifi(dossier, reseau)
	b.outils = outils.Nouveau(dossier, executeur)
	b.scripts = scripts.Nouveau(ctx, scripts.Composants{Dossier: dossier, Socket: cheminSocketScripts,
		Executions: dossierExecutions, Envoyer: b.envoyerOuGarder, Console: b.consoleScript, Fenetres: b.fenetres})
	b.operations = operations.Nouveau(operations.Composants{Dossier: dossier, Moteur: b.scripts})
	b.fournisseur = b.nouveauFournisseur(&agentclient.EtatLocal{}, "", nil, nil)

	b.journaliser("Wi‑Fi de gestion", b.wifi.Demarrer(ctx, b.inst))
	if r, err := agent.LireReglages(dossier); err != nil {
		log.Printf("réglages enregistrés : %v", err)
	} else {
		b.appliquerReglages(r)
	}
	go b.profils.Demarrer(ctx)

	svc := local.Nouveau(local.Composants{
		Dossier: dossier,
		Etat:    func() agentproto.Etat { return b.fournisseurCourant().Etat() },
		Hub:     b.etatHub,
		Appairer: func(ctx context.Context, url, code string) error {
			return appairerHub(ctx, io.Discard, dossier, url, code, nomHote, httpAutoriseEnv())
		},
		Reglages: func() agentproto.Reglages {
			r, _ := agent.LireReglages(dossier)
			return r
		},
		Profils:     b.profils,
		Wifi:        b.wifi,
		Outils:      b.outils,
		Scripts:     b.scripts,
		Fournisseur: b.fournisseurCourant,
		Envoyer:     b.envoyerOuGarder,
		Operations:  b.operations,
	})
	// Read here: servir returns without waiting for the socket.
	socket := cheminSocket
	go func() {
		b.journaliser("socket locale "+socket, local.Servir(ctx, socket, svc))
	}()
	go func() {
		b.journaliser("page web locale", web.Servir(ctx, svc, dossier, adressesDe(interfaceWifi, true), adressesDe(interfaceWifi, false)))
	}()
	// Queued events (technician mode, SSH connections, profiles) are sent
	// within 5 s.
	go func() {
		tic := time.NewTicker(5 * time.Second)
		defer tic.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tic.C:
				viderFile(b.file, b.envoyerHub)
			}
		}
	}()

	attente := false
	for {
		e, ok, err := agentclient.LireEtat(cheminEtat(dossier))
		if err != nil {
			return err
		}
		if !ok {
			if !attente {
				log.Printf("relais-agent %s : boîtier non appairé, en attente d'appairage (page web, menu, relais-agent appairer)", agent.Version)
				attente = true
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(periodeAppairage):
			}
			continue
		}
		attente = false
		err = b.connecter(ctx, e)
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, agentclient.ErrRevoque) {
			return err
		}
		log.Printf("boîtier révoqué par le hub : non provisionné")
		// reglages.json is renamed: the system goes back to the installation
		// values.
		b.appliquerReglages(agentproto.Reglages{})
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(periodeAppairage):
		}
	}
}

// connecter holds the hub connection of the paired box e, until the end
// of ctx or revocation.
func (b *boitier) connecter(ctx context.Context, e agentclient.EtatLocal) error {
	ctx, fin := context.WithCancel(ctx)
	defer fin()

	// RELAIS_INSECURE_HTTP=1 is equivalent to --insecure-http (kept in agent.json).
	e.HTTPAutorise = e.HTTPAutorise || httpAutoriseEnv()
	if u := cmp.Or(e.URLSecours, e.URLAgent); !agentclient.URLHubPermise(u, e.HTTPAutorise) {
		log.Printf("URL de secours %s ignorée : https:// attendu (RELAIS_INSECURE_HTTP=1 ou appairage avec --insecure-http pour un banc d'essai)", u)
	}
	tun := agent.NouveauTunnel(b.dossier, nouveauLien(), &e)
	if err := tun.Monter(); err != nil {
		log.Printf("tunnel non monté, connexion par l'URL de secours : %v", err)
	}
	urlHub := func() string { return urlFichiers(tun.URLs(), tun.Etat()) }
	fichiers, err := agent.OuvrirFichiers(b.dossier, nil, urlHub, e.Jeton)
	if err != nil {
		return err
	}
	// Devices' TFTP drops: announced (offline queue), then uploaded to the
	// hub.
	fichiers.Annoncer = b.envoyerOuGarder
	enregistrements, err := agent.OuvrirEnregistrements(b.dossier, nil, urlHub, e.Jeton)
	if err != nil {
		return err
	}
	f := b.nouveauFournisseur(&e, b.dossier, tun, fichiers)
	// Prepared files, served to devices outside the tunnel. A port that is
	// taken or refused does not stop the agent.
	go func() {
		if err := agent.ServirTFTP(ctx, adresseTFTP, fichiers, filepath.Join(b.dossier, agent.DossierDepots), b.fenetres); err != nil {
			log.Printf("TFTP %s : %v", adresseTFTP, err)
		}
	}()
	go func() {
		if err := agent.ServirHTTP(ctx, adresseHTTP, fichiers); err != nil {
			log.Printf("HTTP %s : %v", adresseHTTP, err)
		}
	}()
	go f.Surveiller(ctx, b.changements)
	go tun.Surveiller(ctx, b.changements)
	connecte := make(chan struct{}, 1)

	c := &agentclient.Client{
		URLAgent:    e.URLAgent,
		Jeton:       e.Jeton,
		CheminEtat:  cheminEtat(b.dossier),
		URLs:        tun.URLs,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour(b.nomHote) },
		Etat:        f.Etat,
		Changements: b.changements,
		Fournisseur: f,
		SurReglages: b.surReglages,
		SurConnecte: func(envoyer func(agentproto.Message) error) {
			tun.Reacquitter(envoyer)
			b.profils.SurConnecte()
			signaler(connecte)
			viderFile(b.file, envoyer)
		},
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTunnel:      func(m agentproto.Message) error { return tun.Gerer(m, c.Envoyer) },
		agentproto.TTechniciens: func(m agentproto.Message) error { return b.techniciens.Gerer(m, c.Envoyer) },
		agentproto.TFichierPreparer: func(m agentproto.Message) error {
			return fichiers.Gerer(ctx, m, c.Envoyer, func() { signaler(b.changements) })
		},
		agentproto.TProfils:         b.profils.Gerer,
		agentproto.TProfilActiver:   b.profils.Gerer,
		agentproto.TProfilConfirmer: b.profils.Gerer,
		agentproto.TClesSSH:         func(m agentproto.Message) error { return b.cles.Gerer(m, c.Envoyer) },
	}
	// Tools started from the hub (outil.*), captures dropped at the hub.
	distant.Brancher(c, b.outils, nil, urlHub)
	// Scripts (scripts, execution.*, cle_publication, lister) and agent
	// update (maj.agent).
	scripts.Brancher(c, b.scripts, urlHub)
	maj.Brancher(c, b.dossier, urlHub)
	// Operations prepared by the hub (operation, operation.annuler) and
	// control of "client" executions: after scripts.Brancher.
	operations.Brancher(ctx, c, b.operations, fichiers.Preparer)

	// A drop refused to a revoked box deprovisions it, like the WebSocket.
	fichiers.SurRevoque = c.SignalerRevocation
	enregistrements.SurRevoque = c.SignalerRevocation
	go enregistrements.Surveiller(ctx, connecte)
	go fichiers.SurveillerDepots(ctx)

	b.mu.Lock()
	b.fournisseur, b.client, b.tunnel, b.etat = f, c, tun, e
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.client, b.tunnel, b.etat = nil, nil, agentclient.EtatLocal{}
		b.mu.Unlock()
	}()
	log.Printf("relais-agent %s : %s (boîtier %d) vers %s", agent.Version, e.Nom, e.BoitierID, strings.Join(tun.URLs(), ", "))
	return c.Executer(ctx)
}

// nouveauFournisseur returns the ports provider, with the state hooks.
// When unpaired, dossierEtat is empty: port IDs are not written
// (agent.json means pairing).
func (b *boitier) nouveauFournisseur(e *agentclient.EtatLocal, dossierEtat string, tun *agent.Tunnel, fichiers *agent.Fichiers) *agent.Fournisseur {
	return agent.NouveauFournisseur(agent.Config{
		Racine: "/", DossierEtat: dossierEtat, Vitesse: 9600, Tunnel: tun, Fichiers: fichiers,
		SocketShell:  agent.SocketShell,
		SocketWeb:    ecran.Socket,
		EtatProfil:   b.profils.Etat,
		EtatWifi:     b.wifi.Etat,
		EtatReglages: func() *agentproto.EtatReglages { return agent.LireEtatReglages(b.dossier) },
		ServeursDNS:  func() []string { return outils.ServeursDNS(b.dossier) },
	}, e)
}

// consoleScript lets a script enter a port's room (recorded local
// session), for the helper library.
func (b *boitier) consoleScript(port string, utilisateurID int64, identifiant string) (aide.Console, error) {
	p, err := b.fournisseurCourant().ConsoleLocale(port, utilisateurID, identifiant, 80, 24)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (b *boitier) fournisseurCourant() *agent.Fournisseur {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fournisseur
}

// surReglages records the hub settings and applies them without blocking
// the connection: reglages.ok acknowledges receipt, etat.reglages reports
// the application. When they arrive during an application, only the
// latest are applied afterwards.
func (b *boitier) surReglages(r agentproto.Reglages) error {
	if err := agent.StockerReglages(b.dossier, r); err != nil {
		return err
	}
	b.reglages.soumettre(r)
	return nil
}

// appliquerReglages applies r (version 0: installation values) to the
// system and to the management Wi‑Fi.
func (b *boitier) appliquerReglages(r agentproto.Reglages) {
	b.application.Lock()
	defer b.application.Unlock()
	_, err := agent.AppliquerReglages(b.dossier, r, b.inst)
	b.journaliser("réglages", err)
	if r.Version > 0 {
		// Without a Wi‑Fi interface, the line is only written on entering this
		// state, not on every settings push.
		err := b.wifi.Appliquer(r)
		sansCarte := errors.Is(err, agent.ErrSansInterfaceWifi)
		if !sansCarte || !b.wifiSansCarte {
			b.journaliser("Wi‑Fi du hub", err)
		}
		b.wifiSansCarte = sansCarte
	}
	signaler(b.changements)
}

// etatHub describes the link to the hub for the web page and the menu.
func (b *boitier) etatHub() local.EtatHub {
	b.mu.Lock()
	c, tun, e := b.client, b.tunnel, b.etat
	b.mu.Unlock()
	if c == nil {
		_, provisionne, _ := agentclient.LireEtat(cheminEtat(b.dossier))
		return local.EtatHub{Provisionne: provisionne}
	}
	h := local.EtatHub{Provisionne: true, EnLigne: c.EnLigne(), Nom: e.Nom, BoitierID: e.BoitierID, URL: e.URLSecours}
	if et := tun.Etat(); et != nil {
		h.Cause = et.Cause
		if h.EnLigne && et.Actif {
			h.Chemin = "tunnel"
		}
	}
	if h.EnLigne && h.Chemin == "" {
		h.Chemin = "secours"
	}
	return h
}

// envoyerHub sends m on the current connection; ErrHorsLigne without one.
func (b *boitier) envoyerHub(m agentproto.Message) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return agentclient.ErrHorsLigne
	}
	return c.Envoyer(m)
}

// envoyerOuGarder sends m to the hub, or keeps it in the queue if it is
// not reachable: it will go out at the next connection.
func (b *boitier) envoyerOuGarder(m agentproto.Message) error {
	if b.envoyerHub(m) == nil {
		return nil
	}
	return b.file.Ajouter(m)
}

// journaliser logs the failure of a component; a component not yet
// delivered (errors.ErrUnsupported) stays silent.
func (b *boitier) journaliser(quoi string, err error) {
	if err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, context.Canceled) {
		log.Printf("%s : %v", quoi, err)
	}
}

// signaler wakes c without blocking.
func signaler(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// adressesDe returns the addresses of interface nom (dedans) or of all
// the others except loopback and tunnels (not dedans), read on each
// call.
func adressesDe(nom string, dedans bool) func() []netip.Addr {
	return func() []netip.Addr {
		ifs, err := agent.InterfacesSysteme()
		if err != nil {
			return nil
		}
		return filtrerAdresses(ifs, nom, dedans)
	}
}

// filtrerAdresses returns the addresses of nom (dedans) or of the other
// interfaces, never those of loopback or of a tunnel.
func filtrerAdresses(ifs []agent.Interface, nom string, dedans bool) []netip.Addr {
	var l []netip.Addr
	for _, i := range ifs {
		if (i.Nom == nom) != dedans || agent.InterfaceTunnel(i.Nom) || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		for _, a := range i.Adresses {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				l = append(l, p.Addr())
			}
		}
	}
	return l
}

// urlFichiers returns the /agent/v1 URL through which to reach the hub
// over HTTP (files, sessions): the tunnel's if it is up, otherwise the
// last one (fallback).
func urlFichiers(urls []string, et *agentproto.EtatTunnel) string {
	if len(urls) == 0 {
		return ""
	}
	if et != nil && et.Actif {
		return urls[0]
	}
	return urls[len(urls)-1]
}

// viderFile sends the event queue; if the hub is unreachable, it waits.
func viderFile(file *agent.Spool, envoyer func(agentproto.Message) error) {
	if err := file.Vider(envoyer); err != nil && !errors.Is(err, agentclient.ErrHorsLigne) {
		log.Printf("file d'événements : %v", err)
	}
}
