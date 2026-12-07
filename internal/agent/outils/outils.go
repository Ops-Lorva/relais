// Package outils porte les outils locaux du boîtier : capture (tshark,
// dumpcap), scan (nmap), ping, traceroute, résolution DNS. Chaque commande
// passe par un systeme.Executeur, arguments séparés. Captures et scans
// sont gardés sur disque (captures/, scans/). Une capture et un scan à la
// fois ; aucun argument venu de l'utilisateur n'est passé sans validation.
package outils

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

// Capture demande une capture de paquets. Le filtre est vérifié par
// dumpcap -f … -d avant de lancer quoi que ce soit.
type Capture struct {
	Interface, Filtre string
	Duree             time.Duration
	TailleMax         int64 // octets
}

// Scan demande un scan nmap.
type Scan struct {
	Profil string // "decouverte" | "ports-courants" | "ssh-telnet"
	Cible  string // CIDR ou IP
}

// Hote est un hôte trouvé par un scan.
type Hote struct {
	IP, MAC, Fabricant, Nom string
	Ports                   []int
	Banniere                string
	// Description : le nom sous lequel l'hôte s'annonce en mDNS, souvent
	// son modèle.
	Description string
	// Genre : "camera" ou "reseau" quand une sonde l'a reconnu.
	Genre string
}

// Resultat est le résultat d'un outil, en cours ou fini.
type Resultat struct {
	ID, Type   string // Type : "capture" | "scan" | "ping" | "traceroute" | "dns"
	Debut, Fin int64  // Fin = 0 : en cours
	Lignes     []string
	Fichier    string // capture : fichier pcapng dans captures/
	Hotes      []Hote
	Erreur     string
}

// Outils lance et suit les outils du boîtier.
type Outils interface {
	Capturer(ctx context.Context, c Capture) (id string, err error)
	Scanner(ctx context.Context, s Scan) (id string, err error)
	Ping(ctx context.Context, cible string, n int) (id string, err error)
	Traceroute(ctx context.Context, cible string) (id string, err error)
	Resoudre(ctx context.Context, nom, serveur string) (Resultat, error)
	// Suivre rend les lignes au fil de l'eau (canal fermé à la fin), puis
	// le résultat.
	Suivre(id string) (<-chan string, func() Resultat, error)
	Arreter(id string) error
	// Liste rend les derniers résultats (captures et scans gardés sur disque).
	Liste() []Resultat
}

// Erreurs rendues avant de lancer quoi que ce soit.
var (
	ErrInvalide       = errors.New("outils : demande invalide")
	ErrOccupe         = errors.New("outils : déjà en cours")
	ErrPlace          = errors.New("outils : moins de 10 % de place libre")
	ErrCibleTropLarge = errors.New("outils : cible plus large qu'un /22 (1024 adresses au plus) : la découper en réseaux plus petits")
	ErrHorsReseau     = errors.New("outils : cible hors des réseaux du boîtier (réseau public, tunnel ou sans route)")
	ErrInconnu        = errors.New("outils : identifiant inconnu")
)

// invalide précise ErrInvalide.
func invalide(format string, args ...any) error {
	return fmt.Errorf("%w : %s", ErrInvalide, fmt.Sprintf(format, args...))
}

// interfaceExclue dit si nom n'est jamais proposée : la boucle locale et
// les tunnels (relais0 vers le hub, wg* d'administration, tun*, tap*).
func interfaceExclue(nom string) bool { return nom == "lo" || agent.InterfaceTunnel(nom) }

// scannable dit si les réseaux de nom peuvent être scannés : ni interface
// exclue, ni Wi‑Fi de gestion (postes des techniciens, pas le réseau
// client).
func scannable(nom string) bool { return !interfaceExclue(nom) && !agent.InterfaceGestion(nom) }

// gardees : nombre de résultats gardés en mémoire.
const gardees = 50

// Nouveau rend les outils, qui écrivent sous dossier (état de l'agent).
// Les commandes longues (capture, scan, ping, traceroute) sont suivies
// ligne à ligne si x le permet (voir Flux).
func Nouveau(dossier string, x systeme.Executeur) Outils { return nouveau(dossier, x, nil) }

// NouveauAvecPlace est Nouveau, la place libre mesurée par place plutôt
// que sur le disque : pour les bancs qui ne maîtrisent pas leur disque.
func NouveauAvecPlace(dossier string, x systeme.Executeur, place func(chemin string) (libre, total uint64, err error)) Outils {
	o := nouveau(dossier, x, nil)
	o.placeLibre = place
	return o
}

func nouveau(dossier string, x systeme.Executeur, f Flux) *lanceur {
	if f == nil {
		f = fluxDe(x)
	}
	return &lanceur{
		dossier:     dossier,
		x:           x,
		flux:        f,
		interfaces:  interfacesSysteme,
		reseaux:     reseauxSysteme,
		routes:      routesSysteme,
		mdns:        identifier,
		placeLibre:  placeLibre,
		serveursDNS: func() []string { return ServeursDNS(dossier) },
		maintenant:  time.Now,
		taches:      map[string]*tache{},
	}
}

// lanceur implémente Outils. Les fonctions sont remplacées en test.
type lanceur struct {
	dossier     string
	x           systeme.Executeur
	flux        Flux
	interfaces  func() ([]string, error)
	reseaux     func() ([]netip.Prefix, error) // connectés ou routés, hors tunnel
	routes      func() (bool, []netip.Prefix)  // route par défaut ? et réseaux des tunnels
	mdns        func(context.Context, []netip.Addr) map[netip.Addr]identiteMDNS
	placeLibre  func(chemin string) (libre, total uint64, err error)
	serveursDNS func() []string // du profil et de secours
	maintenant  func() time.Time

	mu            sync.Mutex
	taches        map[string]*tache
	ordre         []string // du plus ancien au plus récent
	seq           int
	capture, scan string // tâche en cours, "" sinon
}

// nouvelleTache enregistre une tâche de type typ.
func (o *lanceur) nouvelleTache(typ string) *tache {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	t := nouvelleTache(fmt.Sprintf("%s-%d-%d", typ, o.maintenant().Unix(), o.seq), typ, o.maintenant())
	o.taches[t.r.ID] = t
	o.ordre = append(o.ordre, t.r.ID)
	for len(o.ordre) > gardees {
		if vieille := o.taches[o.ordre[0]]; vieille != nil && vieille.resultat().Fin == 0 {
			break // jamais une tâche en cours
		}
		delete(o.taches, o.ordre[0])
		o.ordre = o.ordre[1:]
	}
	return t
}

// oublier retire une tâche qui n'a pas pu démarrer.
func (o *lanceur) oublier(t *tache) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.taches, t.r.ID)
	for i, id := range o.ordre {
		if id == t.r.ID {
			o.ordre = append(o.ordre[:i], o.ordre[i+1:]...)
			break
		}
	}
}

// reserver prend la place unique (capture ou scan) ; liberer la rend.
func (o *lanceur) reserver(place *string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if *place != "" {
		return ErrOccupe
	}
	*place = "reservee"
	return nil
}

func (o *lanceur) occuper(place *string, id string) {
	o.mu.Lock()
	*place = id
	o.mu.Unlock()
}

func (o *lanceur) liberer(place *string) {
	o.mu.Lock()
	*place = ""
	o.mu.Unlock()
}

func (o *lanceur) tache(id string) (*tache, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.taches[id]
	if t == nil {
		return nil, ErrInconnu
	}
	return t, nil
}

func (o *lanceur) Suivre(id string) (<-chan string, func() Resultat, error) {
	t, err := o.tache(id)
	if err != nil {
		return nil, nil, err
	}
	return t.suivre(), t.resultat, nil
}

func (o *lanceur) Arreter(id string) error {
	t, err := o.tache(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	arreter, fini := t.arreter, t.r.Fin != 0
	t.mu.Unlock()
	if fini || arreter == nil {
		return nil
	}
	return arreter()
}

// Liste rend les résultats en mémoire, du plus récent au plus ancien,
// puis les captures et scans gardés sur disque qu'ils ne couvrent pas.
func (o *lanceur) Liste() []Resultat {
	o.mu.Lock()
	taches := make([]*tache, 0, len(o.ordre))
	for i := len(o.ordre) - 1; i >= 0; i-- {
		taches = append(taches, o.taches[o.ordre[i]])
	}
	o.mu.Unlock()
	var l []Resultat
	vus := map[string]bool{}
	for _, t := range taches {
		r := t.resultat()
		l = append(l, r)
		if r.Fichier != "" {
			vus[r.Type+"/"+r.Fichier] = true
		}
	}
	for _, r := range append(capturesSurDisque(o.dossier), scansSurDisque(o.dossier)...) {
		if !vus[r.Type+"/"+r.Fichier] {
			l = append(l, r)
		}
	}
	return l
}
