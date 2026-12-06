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
	"sort"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/invite"
)

// Version est remplacée à la compilation par -ldflags "-X …/internal/agent.Version=…".
var Version = "dev"

// Config règle l'agent.
type Config struct {
	Racine, DossierEtat string
	SocketShell         string    // socket de relais-shell ; vide : shell non servi
	SocketWeb           string    // socket de relais-web ; vide : écran web non servi
	Vitesse             int       // vitesse d'un port dont la vitesse n'est pas trouvée
	Tunnel              *Tunnel   // nil : pas d'état de tunnel remonté
	Fichiers            *Fichiers // nil : pas de fichiers remontés
	// Crochets d'état posés par le service du boîtier ; nil : rien remonté.
	EtatProfil   func() *agentproto.ProfilEtat
	EtatWifi     func() *agentproto.EtatWifi
	EtatReglages func() *agentproto.EtatReglages
	// ServeursDNS rend les serveurs DNS acceptés par l'outil DNS ; nil :
	// rien remonté.
	ServeursDNS func() []string
}

// Raisons de refus ou de fin d'un flux, envoyées telles quelles au hub.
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

// port est l'état d'un port connu (présent ou non).
type port struct {
	id                      string
	det                     PortDetecte
	present, repond, ouvert bool
	verrou                  sync.Mutex // tenu pendant une sonde
	// nomLu est le nom lu sur l'invite par la dernière sonde ; hostname,
	// remonté au hub, le dernier nom lu par deux sondes de suite. En
	// mémoire seulement, oubliés au retrait de l'adaptateur.
	nomLu, hostname string
}

// oublierNom oublie le nom lu d'un port ; f.mu est tenu.
func (p *port) oublierNom() { p.nomLu, p.hostname = "", "" }

// Fournisseur sert les ports série du boîtier au client.
type Fournisseur struct {
	cfg      Config
	vitesses *Vitesses // trouvées par la sonde, gardées sous DossierEtat

	mu          sync.Mutex
	etat        *agentclient.EtatLocal
	ports       map[string]*port  // par ID
	salles      map[string]*Salle // par ID, créées à la première console
	changements chan<- struct{}
	shells      int  // shells ouverts, maxShells au plus
	web         bool // un écran web est ouvert

	cibleTCP string // adresse jointe par un flux tcp : CibleSSH hors des tests
	// Ouverture d'une connexion tcp et adresses interdites à un flux tcp :
	// remplacées dans les tests.
	composerTCP    func(ctx context.Context, adresse string) (net.Conn, error)
	reseauxBoitier func() []netip.Prefix
}

// NouveauFournisseur détecte les ports et attribue leurs IDs. etat porte
// les IDs déjà donnés ; les nouveaux y sont ajoutés et enregistrés.
func NouveauFournisseur(cfg Config, etat *agentclient.EtatLocal) *Fournisseur {
	if cfg.Vitesse == 0 {
		cfg.Vitesse = 9600
	}
	if cfg.Racine == "" {
		cfg.Racine = "/"
	}
	f := &Fournisseur{cfg: cfg, etat: etat, ports: map[string]*port{}, salles: map[string]*Salle{}, cibleTCP: agentproto.CibleSSH,
		composerTCP: composerTCP, reseauxBoitier: reseauxBoitier}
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

// detecter relit les ports et dit si leur présence a changé.
func (f *Fournisseur) detecter() bool {
	detectes, err := DetecterPorts(f.cfg.Racine)
	if err != nil {
		log.Printf("détection des ports : %v", err)
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := AttribuerIDs(detectes, f.etat.Ports)
	if len(ids) != len(f.etat.Ports) {
		// L'état local est partagé avec le tunnel.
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

// enregistrer écrit agent.json ; f.mu et agentclient.VerrouEtat sont tenus.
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

// Bonjour construit le premier message du boîtier.
func (f *Fournisseur) Bonjour(nomHote string) agentproto.Bonjour {
	return agentproto.Bonjour{
		VersionProto: agentproto.VersionProto,
		VersionAgent: Version,
		NomHote:      nomHote,
		Arch:         ArchPaquet(),
		Etat:         f.Etat(),
	}
}

// Etat décrit les ports, le réseau et les équipements (vides au jalon 1).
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
		Reseau:      LireReseau(f.cfg.Racine, InterfacesSysteme, ProfilNmcli),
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

// Ouvrir ouvre un flux du hub : console (le hub entre dans la salle d'un
// port ; un seul flux du hub par port, la page web locale pouvant y être
// aussi), shell, tcp ou web (docs/protocole-agent.md § 12).
func (f *Fournisseur) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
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

// vitesse rend la vitesse du port : celle trouvée par la sonde (auto), la
// vitesse par défaut sinon.
func (f *Fournisseur) vitesse(p *port) (int, bool) {
	if v := f.vitesses.Vitesse(p.det.Cle); v != 0 {
		return v, true
	}
	return f.cfg.Vitesse, false
}

// salle rend la salle d'un port présent.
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

// ouvrirLigne ouvre la ligne série du port pour sa salle ; le port est
// marqué ouvert (plus sondé) jusqu'à la fermeture de la ligne.
func (f *Fournisseur) ouvrirLigne(p *port) (io.ReadWriteCloser, error) {
	f.mu.Lock()
	if !p.present {
		f.mu.Unlock()
		return nil, ErrAdaptateurAbsent
	}
	p.ouvert = true
	chemin := p.det.Chemin
	f.mu.Unlock()

	// Attendre la fin d'une sonde en cours : elle a pu trouver la vitesse.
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

// ligneSerie est la ligne d'une salle : sa fermeture libère le port.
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

// fluxPort est la place du hub dans la salle d'un port.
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

// retire marque le port absent quand l'adaptateur disparaît en plein flux.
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

// Raison dit pourquoi le flux s'est terminé côté boîtier.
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

// Surveiller redétecte les ports toutes les 5 s et sonde les ports libres
// toutes les 30 s, en signalant chaque changement sur changements. Rien
// n'est plus écrit (vitesses.json) une fois ctx fini.
func (f *Fournisseur) Surveiller(ctx context.Context, changements chan<- struct{}) {
	f.mu.Lock()
	f.changements = changements
	f.mu.Unlock()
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

// serieSondee est un port ouvert par la sonde, fermé dès la fin de son
// contexte.
type serieSondee struct {
	*Serie
	arret func() bool
}

func (s serieSondee) Close() error {
	s.arret()
	return s.Serie.Close()
}

// sonder cherche la vitesse de chaque port présent et libre (TrouverVitesse,
// la vitesse gardée d'abord) et garde celle trouvée, puis lit le nom d'hôte
// sur l'invite reçue (invite.Lire) ; rend vrai si une réponse, une vitesse
// ou le nom remonté a changé. Un nom n'est remonté qu'une fois lu par deux
// sondes de suite : une invite qui défile pendant un redémarrage ne donne
// pas de nom passager. Sans nom lisible (mot de passe demandé, rien de
// reçu), le nom remonté reste. La fin de ctx arrête la recherche, et une
// vitesse trouvée après n'est pas gardée.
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
			// L'arrêt ferme le port : l'écoute en cours rend la main.
			return serieSondee{s, context.AfterFunc(ctx, func() { s.Close() })}, nil
		}
		// Une console ouverte entre-temps, ou l'arrêt, arrête la recherche.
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
