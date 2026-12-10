package agent

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/invite"
)

// Version is replaced at build time by -ldflags "-X …/internal/agent.Version=…".
var Version = "dev"

// Config configures the agent.
type Config struct {
	Racine, DossierEtat string
	SocketShell         string    // relais-shell socket; empty: shell not served
	SocketWeb           string    // relais-web socket; empty: web screen not served
	Vitesse             int       // speed of a port whose speed is not found
	Tunnel              *Tunnel   // nil: no tunnel state reported
	Fichiers            *Fichiers // nil: no files reported
	// State hooks set by the box's service; nil: nothing reported.
	EtatProfil   func() *agentproto.ProfilEtat
	EtatWifi     func() *agentproto.EtatWifi
	EtatReglages func() *agentproto.EtatReglages
	// ServeursDNS returns the DNS servers accepted by the DNS tool; nil:
	// nothing reported.
	ServeursDNS func() []string
	// Lite: agent on a shared host (agentproto.ModeLite). Serial ports are
	// never enumerated, only the streams of agentproto.LiteStreamAllowed
	// are served, nmcli is never run and the host's virtual interfaces are
	// not reported.
	Lite bool
	// Capabilities are announced in bonjour in lite (LiteCapabilities).
	Capabilities []string
}

// Reasons for refusing or ending a stream, sent as is to the hub.
var (
	ErrPortInconnu      = errors.New("port inconnu")
	ErrPortOccupe       = errors.New("port occupé")
	ErrAdaptateurAbsent = errors.New("adaptateur absent")
	ErrTypeNonServi     = errors.New("type de flux non servi")
	ErrCibleRefusee     = errors.New("cible refusée")
	ErrTropDeShells     = errors.New("trop de shells")
	ErrConnexionRefusee = errors.New("connexion refusée")
)

const (
	raisonRetire  = "adaptateur retiré"
	periodeDetect = 5 * time.Second
	periodeSonde  = 30 * time.Second
)

// port is the state of a known port (present or not).
type port struct {
	id                      string
	det                     PortDetecte
	present, repond, ouvert bool
	verrou                  sync.Mutex // held during a probe
	// nomLu is the name read from the prompt by the last probe; hostname,
	// reported to the hub, the last name read by two probes in a row. In
	// memory only, forgotten when the adapter is removed.
	nomLu, hostname string
}

// oublierNom forgets the read name of a port; f.mu is held.
func (p *port) oublierNom() { p.nomLu, p.hostname = "", "" }

// Fournisseur serves the box's serial ports to the client.
type Fournisseur struct {
	cfg      Config
	vitesses *Vitesses // found by the probe, kept under DossierEtat

	mu          sync.Mutex
	etat        *agentclient.EtatLocal
	ports       map[string]*port  // by ID
	salles      map[string]*Salle // by ID, created at the first console
	changements chan<- struct{}
	shells      int  // open shells, maxShells at most
	web         bool // a web screen is open

	cibleTCP string // address reached by a tcp stream: CibleSSH outside tests
	// Opening a tcp connection and addresses forbidden to a tcp stream:
	// replaced in tests.
	composerTCP    func(ctx context.Context, adresse string) (net.Conn, error)
	reseauxBoitier func() []netip.Prefix
	// adressesLAN: the host's LAN addresses, reached by a lite agent's tcp
	// streams; replaced in tests.
	adressesLAN func() []netip.Addr
	// Interfaces and active NetworkManager profile reported in the state:
	// replaced in tests.
	listInterfaces func() ([]Interface, error)
	activeProfile  func() (string, error)
}

// NouveauFournisseur detects the ports and assigns their IDs. etat carries
// the IDs already assigned; new ones are added to it and recorded.
func NouveauFournisseur(cfg Config, etat *agentclient.EtatLocal) *Fournisseur {
	if cfg.Vitesse == 0 {
		cfg.Vitesse = 9600
	}
	if cfg.Racine == "" {
		cfg.Racine = "/"
	}
	f := &Fournisseur{cfg: cfg, etat: etat, ports: map[string]*port{}, salles: map[string]*Salle{}, cibleTCP: agentproto.CibleSSH,
		composerTCP: composerTCP, reseauxBoitier: reseauxBoitier, adressesLAN: adressesLAN, listInterfaces: InterfacesSysteme, activeProfile: ProfilNmcli}
	f.vitesses = &Vitesses{parCle: map[string]int{}}
	if cfg.DossierEtat != "" {
		v, err := ChargerVitesses(cfg.DossierEtat)
		if err != nil {
			log.Printf("vitesses des consoles : %v", err)
		} else {
			f.vitesses = v
		}
	}
	f.detecter()
	return f
}

// detecter rereads the ports and says whether their presence changed.
// Never in lite: the host's serial ports are not ours.
func (f *Fournisseur) detecter() bool {
	if f.cfg.Lite {
		return false
	}
	detectes, err := DetecterPorts(f.cfg.Racine)
	if err != nil {
		log.Printf("détection des ports : %v", err)
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := AttribuerIDs(detectes, f.etat.Ports)
	if len(ids) != len(f.etat.Ports) {
		// The local state is shared with the tunnel.
		agentclient.VerrouEtat.Lock()
		f.etat.Ports = ids
		f.enregistrer()
		agentclient.VerrouEtat.Unlock()
	}
	presents := map[string]PortDetecte{}
	for _, d := range detectes {
		presents[ids[d.Cle]] = d
	}
	change := false
	for cle, id := range ids {
		p := f.ports[id]
		if p == nil {
			p = &port{id: id, det: PortDetecte{Cle: cle, Nom: nomDepuisCle(cle)}}
			f.ports[id] = p
		}
		d, present := presents[id]
		if present {
			p.det = d
		}
		if p.present != present {
			change = true
			p.present = present
			if !present {
				p.repond = false
				p.oublierNom()
			}
		}
	}
	return change
}

// enregistrer writes agent.json; f.mu and agentclient.VerrouEtat are held.
func (f *Fournisseur) enregistrer() {
	if f.cfg.DossierEtat == "" {
		return
	}
	if err := agentclient.EcrireEtat(filepath.Join(f.cfg.DossierEtat, "agent.json"), *f.etat); err != nil {
		log.Printf("enregistrement des IDs de ports : %v", err)
	}
}

func (f *Fournisseur) signaler() {
	f.mu.Lock()
	c := f.changements
	f.mu.Unlock()
	if c == nil {
		return
	}
	select {
	case c <- struct{}{}:
	default:
	}
}

// Bonjour builds the box's first message.
func (f *Fournisseur) Bonjour(nomHote string) agentproto.Bonjour {
	b := agentproto.Bonjour{
		VersionProto: agentproto.VersionProto,
		VersionAgent: Version,
		NomHote:      nomHote,
		Arch:         ArchPaquet(),
		Etat:         f.Etat(),
	}
	if f.cfg.Lite {
		b.Mode = agentproto.ModeLite
		b.Capabilities = f.cfg.Capabilities
	}
	return b
}

// Etat describes the ports, the network and the devices (empty at
// milestone 1).
func (f *Fournisseur) Etat() agentproto.Etat {
	f.mu.Lock()
	ports := make([]agentproto.Port, 0, len(f.ports))
	for _, p := range f.ports {
		vitesse, auto := f.vitesse(p)
		ports = append(ports, agentproto.Port{
			ID: p.id, Nom: p.det.Nom, Adaptateur: p.present, Repond: p.repond, Vitesse: vitesse, VitesseAuto: auto,
			Hostname: p.hostname,
		})
	}
	f.mu.Unlock()
	sort.Slice(ports, func(i, j int) bool { return numeroConsole(ports[i].ID) < numeroConsole(ports[j].ID) })
	e := agentproto.Etat{
		Ports:       ports,
		Reseau:      f.lireReseau(),
		Equipements: []agentproto.Equipement{},
	}
	if f.cfg.ServeursDNS != nil {
		e.Reseau.DNS = f.cfg.ServeursDNS()
	}
	if f.cfg.Tunnel != nil {
		e.Tunnel = f.cfg.Tunnel.Etat()
	}
	if f.cfg.Fichiers != nil {
		if l := f.cfg.Fichiers.Liste(); len(l) > 0 {
			e.Fichiers = l
		}
	}
	if f.cfg.EtatProfil != nil {
		e.Profil = f.cfg.EtatProfil()
	}
	if f.cfg.EtatWifi != nil {
		e.Wifi = f.cfg.EtatWifi()
	}
	if f.cfg.EtatReglages != nil {
		e.Reglages = f.cfg.EtatReglages()
	}
	return e
}

// lireReseau reads the network part of the state; in lite, without nmcli
// and without the host's virtual interfaces.
func (f *Fournisseur) lireReseau() agentproto.Reseau {
	if !f.cfg.Lite {
		return LireReseau(f.cfg.Racine, f.listInterfaces, f.activeProfile)
	}
	interfaces := func() ([]Interface, error) {
		l, err := f.listInterfaces()
		return slices.DeleteFunc(l, func(i Interface) bool { return VirtualInterface(i.Nom) }), err
	}
	return LireReseau(f.cfg.Racine, interfaces, func() (string, error) { return "", errors.ErrUnsupported })
}

// Ouvrir opens a stream from the hub: console (the hub enters a port's
// room; a single hub stream per port, the local web page possibly being
// there too), shell, tcp or web (docs/protocole-agent.md § 12).
func (f *Fournisseur) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if f.cfg.Lite && !agentproto.LiteStreamAllowed(o) {
		return nil, agentproto.ErrLiteRefused
	}
	switch o.Type {
	case agentproto.TypeConsole:
	case agentproto.TypeShell:
		return f.ouvrirShell(o)
	case agentproto.TypeTCP:
		return f.ouvrirTCP(ctx, o)
	case agentproto.TypeWeb:
		return f.ouvrirWeb(o)
	default:
		return nil, ErrTypeNonServi
	}
	s, err := f.salle(o.Port)
	if err != nil {
		return nil, err
	}
	pl, err := s.entrer(true, 0, "", 0, 0)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	p := f.ports[o.Port]
	f.mu.Unlock()
	return &fluxPort{f: f, p: p, s: pl}, nil
}

// vitesse returns the port's speed: the one found by the probe (auto),
// the default speed otherwise.
func (f *Fournisseur) vitesse(p *port) (int, bool) {
	if v := f.vitesses.Vitesse(p.det.Cle); v != 0 {
		return v, true
	}
	return f.cfg.Vitesse, false
}

// salle returns the room of a present port.
func (f *Fournisseur) salle(id string) (*Salle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.ports[id]
	switch {
	case p == nil:
		return nil, ErrPortInconnu
	case !p.present:
		return nil, ErrAdaptateurAbsent
	}
	s := f.salles[id]
	if s == nil {
		s = NouvelleSalle(id, func() (io.ReadWriteCloser, error) { return f.ouvrirLigne(p) }, true)
		s.dossier = f.cfg.DossierEtat
		f.salles[id] = s
	}
	return s, nil
}

// ouvrirLigne opens the port's serial line for its room; the port is
// marked open (no longer probed) until the line is closed.
func (f *Fournisseur) ouvrirLigne(p *port) (io.ReadWriteCloser, error) {
	f.mu.Lock()
	if !p.present {
		f.mu.Unlock()
		return nil, ErrAdaptateurAbsent
	}
	p.ouvert = true
	chemin := p.det.Chemin
	f.mu.Unlock()

	// Wait for the end of a probe in progress: it may have found the speed.
	p.verrou.Lock()
	p.verrou.Unlock()

	f.mu.Lock()
	vitesse, _ := f.vitesse(p)
	f.mu.Unlock()
	s, err := OuvrirSerie(chemin, vitesse)
	if err != nil {
		f.mu.Lock()
		p.ouvert = false
		f.mu.Unlock()
		return nil, err
	}
	return &ligneSerie{Serie: s, fin: func() {
		f.mu.Lock()
		p.ouvert = false
		f.mu.Unlock()
	}}, nil
}

// ligneSerie is a room's line: closing it frees the port.
type ligneSerie struct {
	*Serie
	une sync.Once
	fin func()
}

func (l *ligneSerie) Close() error {
	err := l.Serie.Close()
	l.une.Do(l.fin)
	return err
}

// fluxPort is the hub's seat in a port's room.
type fluxPort struct {
	f *Fournisseur
	p *port
	s *Place

	mu     sync.Mutex
	raison string
	ferme  bool
}

func (fp *fluxPort) Read(b []byte) (int, error) {
	n, err := fp.s.Read(b)
	if err == io.EOF {
		fp.retire()
	}
	return n, err
}

func (fp *fluxPort) Write(b []byte) (int, error) {
	n, err := fp.s.Write(b)
	if err == io.EOF {
		fp.retire()
	}
	return n, err
}

// retire marks the port absent when the adapter disappears mid-stream.
func (fp *fluxPort) retire() {
	fp.mu.Lock()
	if fp.ferme || fp.raison != "" {
		fp.mu.Unlock()
		return
	}
	fp.raison = raisonRetire
	fp.mu.Unlock()
	fp.f.mu.Lock()
	fp.p.present = false
	fp.p.repond = false
	fp.p.oublierNom()
	fp.f.mu.Unlock()
	fp.f.signaler()
}

// Raison says why the stream ended on the box side.
func (fp *fluxPort) Raison() string {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return fp.raison
}

func (fp *fluxPort) Close() error {
	fp.mu.Lock()
	if fp.ferme {
		fp.mu.Unlock()
		return nil
	}
	fp.ferme = true
	fp.mu.Unlock()
	return fp.s.Close()
}

func (fp *fluxPort) Taille(cols, lignes int) error { return fp.s.Taille(cols, lignes) }
func (fp *fluxPort) Break() error                  { return fp.s.Break() }

// Surveiller re-detects the ports every 5 s and probes the free ports
// every 30 s, signalling each change on changements. Nothing more is
// written (vitesses.json) once ctx is done.
func (f *Fournisseur) Surveiller(ctx context.Context, changements chan<- struct{}) {
	f.mu.Lock()
	f.changements = changements
	f.mu.Unlock()
	if f.cfg.Lite {
		return
	}
	detect := time.NewTicker(periodeDetect)
	defer detect.Stop()
	sonde := time.NewTicker(periodeSonde)
	defer sonde.Stop()
	if f.sonder(ctx) {
		f.signaler()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-detect.C:
			if f.detecter() {
				f.sonder(ctx)
				f.signaler()
			}
		case <-sonde.C:
			if f.sonder(ctx) {
				f.signaler()
			}
		}
	}
}

// serieSondee is a port opened by the probe, closed as soon as its
// context ends.
type serieSondee struct {
	*Serie
	arret func() bool
}

func (s serieSondee) Close() error {
	s.arret()
	return s.Serie.Close()
}

// sonder looks for the speed of each present and free port
// (TrouverVitesse, the kept speed first) and keeps the one found, then
// reads the host name from the prompt received (invite.Lire); returns
// true if a response, a speed or the reported name changed. A name is
// only reported once read by two probes in a row: a prompt scrolling by
// during a reboot does not give a transient name. Without a readable name
// (password requested, nothing received), the reported name stays. The
// end of ctx stops the search, and a speed found afterwards is not kept.
func (f *Fournisseur) sonder(ctx context.Context) bool {
	f.mu.Lock()
	ids := make([]string, 0, len(f.ports))
	for id := range f.ports {
		ids = append(ids, id)
	}
	f.mu.Unlock()
	change := false
	for _, id := range ids {
		f.mu.Lock()
		p := f.ports[id]
		if !p.present || p.ouvert {
			f.mu.Unlock()
			continue
		}
		p.verrou.Lock()
		chemin, cle := p.det.Chemin, p.det.Cle
		f.mu.Unlock()

		ouvrir := func(v int) (io.ReadWriteCloser, error) {
			s, err := OuvrirSerie(chemin, v)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					log.Printf("sonde de %s : %v", id, err)
				}
				return nil, err
			}
			// Stopping closes the port: the listen in progress returns.
			return serieSondee{s, context.AfterFunc(ctx, func() { s.Close() })}, nil
		}
		// A console opened in the meantime, or the stop, stops the search.
		libre := func() bool {
			if ctx.Err() != nil {
				return false
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			return p.present && !p.ouvert
		}
		connue := f.vitesses.Vitesse(cle)
		vitesse, recu, repond := trouverVitesse(ouvrir, libre, connue)
		if ctx.Err() != nil {
			p.verrou.Unlock()
			return change
		}
		if repond && vitesse != connue {
			if err := f.vitesses.Garder(cle, vitesse); err != nil {
				log.Printf("vitesse de %s : %v", id, err)
			}
			change = true
		}
		p.verrou.Unlock()

		nom, _ := invite.Lire(recu)
		f.mu.Lock()
		if p.present && !p.ouvert {
			if p.repond != repond {
				p.repond = repond
				change = true
			}
			if nom != "" && nom == p.nomLu && nom != p.hostname {
				p.hostname = nom
				change = true
			}
			p.nomLu = nom
		}
		f.mu.Unlock()
	}
	return change
}
