package main

import (
	"cmp"
	"context"
	"errors"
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

// Réglages du service, remplacés en test.
var (
	// executeur lance nmcli, tshark, nmap… pour les composants du boîtier.
	executeur systeme.Executeur = systeme.ExecuteurSysteme{}
	// cheminSocket est l'API locale (page web, menu SSH).
	cheminSocket = local.CheminSocket
	// cheminSocketScripts et dossierExecutions servent l'exécuteur et
	// l'aide des scripts (relais-script).
	cheminSocketScripts = scripts.CheminSocket
	dossierExecutions   = scripts.DossierExecutions
	// cheminInstallation porte les valeurs d'install.sh.
	cheminInstallation = agent.CheminInstallation
	// Ports où l'agent sert les fichiers préparés aux équipements.
	adresseTFTP = ":69"
	adresseHTTP = ":8069"
	// periodeAppairage : non appairé, intervalle entre deux lectures
	// d'agent.json (appairage par la page web, le menu ou la ligne de
	// commande).
	periodeAppairage = 5 * time.Second
)

// interfaceWifi porte le Wi‑Fi de gestion, servi à part par la page web
// locale.
const interfaceWifi = nm.InterfaceWifi

// boitier assemble les composants du boîtier, appairé ou non.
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
	fenetres         *fenetres.Fenetres // dépôts TFTP attendus par les exécutions
	changements      chan struct{}
	reglages         *appliqueur // réglages du hub, un à la fois
	application      sync.Mutex  // une application des réglages à la fois
	wifiSansCarte    bool        // dernier Wi‑Fi du hub sans interface (sous application)

	mu          sync.Mutex
	fournisseur *agent.Fournisseur
	client      *agentclient.Client
	tunnel      *agent.Tunnel
	etat        agentclient.EtatLocal // appairage en cours, zéro sinon
}

// servir est le service du boîtier. Non appairé, il tient la page web, la
// socket locale, le Wi‑Fi de gestion et les réglages d'installation, et
// attend un appairage ; appairé, il se connecte au hub. Un boîtier révoqué
// (agentclient.ErrRevoque) repasse en attente d'appairage.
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
	// Lu ici : servir rend la main sans attendre la socket.
	socket := cheminSocket
	go func() {
		b.journaliser("socket locale "+socket, local.Servir(ctx, socket, svc))
	}()
	go func() {
		b.journaliser("page web locale", web.Servir(ctx, svc, dossier, adressesDe(interfaceWifi, true), adressesDe(interfaceWifi, false)))
	}()
	// Les événements mis en file (mode technicien, connexions SSH,
	// profils) partent dans les 5 s.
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
		// reglages.json est renommé : le système repasse aux valeurs
		// d'installation.
		b.appliquerReglages(agentproto.Reglages{})
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(periodeAppairage):
		}
	}
}

// connecter tient la connexion au hub du boîtier appairé e, jusqu'à la fin
// de ctx ou la révocation.
func (b *boitier) connecter(ctx context.Context, e agentclient.EtatLocal) error {
	ctx, fin := context.WithCancel(ctx)
	defer fin()

	// RELAIS_INSECURE_HTTP=1 vaut --insecure-http (gardé dans agent.json).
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
	// Dépôts TFTP des équipements : annoncés (file hors ligne), puis
	// téléversés au hub.
	fichiers.Annoncer = b.envoyerOuGarder
	enregistrements, err := agent.OuvrirEnregistrements(b.dossier, nil, urlHub, e.Jeton)
	if err != nil {
		return err
	}
	f := b.nouveauFournisseur(&e, b.dossier, tun, fichiers)
	// Fichiers préparés, servis aux équipements hors du tunnel. Un port
	// pris ou refusé n'arrête pas l'agent.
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
	// Outils lancés depuis le hub (outil.*), captures déposées au hub.
	distant.Brancher(c, b.outils, nil, urlHub)
	// Scripts (scripts, execution.*, cle_publication, lister) et mise à
	// jour de l'agent (maj.agent).
	scripts.Brancher(c, b.scripts, urlHub)
	maj.Brancher(c, b.dossier, urlHub)
	// Opérations préparées par le hub (operation, operation.annuler) et
	// contrôle des exécutions « client » : après scripts.Brancher.
	operations.Brancher(ctx, c, b.operations, fichiers.Preparer)

	// Un dépôt refusé à un boîtier révoqué le déprovisionne, comme le
	// WebSocket.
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

// nouveauFournisseur rend le fournisseur des ports, avec les crochets
// d'état. Non appairé, dossierEtat vide : les IDs de ports ne sont pas
// écrits (agent.json vaut appairage).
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

// consoleScript fait entrer un script dans la salle d'un port (session
// locale enregistrée), pour la bibliothèque d'aide.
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

// surReglages enregistre les réglages du hub et les applique sans bloquer
// la connexion : reglages.ok accuse la réception, etat.reglages dit
// l'application. Arrivés pendant une application, seuls les derniers
// sont appliqués ensuite.
func (b *boitier) surReglages(r agentproto.Reglages) error {
	if err := agent.StockerReglages(b.dossier, r); err != nil {
		return err
	}
	b.reglages.soumettre(r)
	return nil
}

// appliquerReglages applique r (version 0 : valeurs d'installation) au
// système et au Wi‑Fi de gestion.
func (b *boitier) appliquerReglages(r agentproto.Reglages) {
	b.application.Lock()
	defer b.application.Unlock()
	_, err := agent.AppliquerReglages(b.dossier, r, b.inst)
	b.journaliser("réglages", err)
	if r.Version > 0 {
		// Sans interface Wi‑Fi, la ligne n'est écrite qu'au passage dans cet
		// état, pas à chaque envoi de réglages.
		err := b.wifi.Appliquer(r)
		sansCarte := errors.Is(err, agent.ErrSansInterfaceWifi)
		if !sansCarte || !b.wifiSansCarte {
			b.journaliser("Wi‑Fi du hub", err)
		}
		b.wifiSansCarte = sansCarte
	}
	signaler(b.changements)
}

// etatHub décrit le lien au hub pour la page web et le menu.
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

// envoyerHub envoie m sur la connexion courante ; ErrHorsLigne sans elle.
func (b *boitier) envoyerHub(m agentproto.Message) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return agentclient.ErrHorsLigne
	}
	return c.Envoyer(m)
}

// envoyerOuGarder envoie m au hub, ou le garde en file s'il n'est pas
// joignable : il partira à la prochaine connexion.
func (b *boitier) envoyerOuGarder(m agentproto.Message) error {
	if b.envoyerHub(m) == nil {
		return nil
	}
	return b.file.Ajouter(m)
}

// journaliser note l'échec d'un composant ; un composant pas encore livré
// (errors.ErrUnsupported) se tait.
func (b *boitier) journaliser(quoi string, err error) {
	if err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, context.Canceled) {
		log.Printf("%s : %v", quoi, err)
	}
}

// signaler réveille c sans bloquer.
func signaler(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// adressesDe rend les adresses de l'interface nom (dedans) ou de toutes
// les autres hors boucle locale et tunnels (pas dedans), lues à chaque
// appel.
func adressesDe(nom string, dedans bool) func() []netip.Addr {
	return func() []netip.Addr {
		ifs, err := agent.InterfacesSysteme()
		if err != nil {
			return nil
		}
		return filtrerAdresses(ifs, nom, dedans)
	}
}

// filtrerAdresses rend les adresses de nom (dedans) ou des autres
// interfaces, jamais celles de la boucle locale ni d'un tunnel.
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

// urlFichiers rend l'URL /agent/v1 par laquelle joindre le hub en HTTP
// (fichiers, sessions) : celle du tunnel s'il est actif, sinon la dernière
// (secours).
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
