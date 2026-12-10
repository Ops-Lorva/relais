// Package outils carries the box's local tools: capture (tshark,
// dumpcap), scan (nmap), ping, traceroute, DNS resolution. Each command
// goes through a systeme.Executeur, separate arguments. Captures and
// scans are kept on disk (captures/, scans/). One capture and one scan at
// a time; no argument coming from the user is passed without validation.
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

// Capture requests a packet capture. The filter is checked by dumpcap
// -f … -d before starting anything.
type Capture struct {
	Interface, Filtre string
	Duree             time.Duration
	TailleMax         int64 // bytes
}

// Scan requests an nmap scan.
type Scan struct {
	Profil string // "decouverte" | "ports-courants" | "ssh-telnet"
	Cible  string // CIDR or IP
}

// Hote is a host found by a scan.
type Hote struct {
	IP, MAC, Fabricant, Nom string
	Ports                   []int
	Banniere                string
	// Description: the name under which the host announces itself over mDNS,
	// often its model.
	Description string
	// Genre: "camera" or "reseau" when a probe recognised it.
	Genre string
}

// Resultat is a tool's result, in progress or finished.
type Resultat struct {
	ID, Type   string // Type : "capture" | "scan" | "ping" | "traceroute" | "dns"
	Debut, Fin int64  // Fin = 0: in progress
	Lignes     []string
	Fichier    string // capture: pcapng file in captures/
	Hotes      []Hote
	Erreur     string
}

// Outils starts and follows the box's tools.
type Outils interface {
	Capturer(ctx context.Context, c Capture) (id string, err error)
	Scanner(ctx context.Context, s Scan) (id string, err error)
	Ping(ctx context.Context, cible string, n int) (id string, err error)
	Traceroute(ctx context.Context, cible string) (id string, err error)
	Resoudre(ctx context.Context, nom, serveur string) (Resultat, error)
	// Suivre returns the lines as they come (channel closed at the end), then
	// the result.
	Suivre(id string) (<-chan string, func() Resultat, error)
	Arreter(id string) error
	// Liste returns the last results (captures and scans kept on disk).
	Liste() []Resultat
}

// Errors returned before starting anything.
var (
	ErrInvalide       = errors.New("outils : demande invalide")
	ErrOccupe         = errors.New("outils : déjà en cours")
	ErrPlace          = errors.New("outils : moins de 10 % de place libre")
	ErrCibleTropLarge = errors.New("outils : cible plus large qu'un /22 (1024 adresses au plus) : la découper en réseaux plus petits")
	ErrHorsReseau     = errors.New("outils : cible hors des réseaux du boîtier (réseau public, tunnel ou sans route)")
	ErrInconnu        = errors.New("outils : identifiant inconnu")
)

// invalide details ErrInvalide.
func invalide(format string, args ...any) error {
	return fmt.Errorf("%w : %s", ErrInvalide, fmt.Sprintf(format, args...))
}

// interfaceExclue says whether nom is never offered: loopback and tunnels
// (relais0 to the hub, administration wg*, tun*, tap*).
func interfaceExclue(nom string) bool { return nom == "lo" || agent.InterfaceTunnel(nom) }

// scannable says whether nom's networks may be scanned: neither an
// excluded interface nor the management Wi‑Fi (technicians'
// workstations, not the client's network).
func scannable(nom string) bool { return !interfaceExclue(nom) && !agent.InterfaceGestion(nom) }

// excluded says whether nom is never offered by these tools.
func (o *lanceur) excluded(nom string) bool {
	return interfaceExclue(nom) || (o.lite && agent.VirtualInterface(nom))
}

// gardees: number of results kept in memory.
const gardees = 50

// Nouveau returns the tools, which write under dossier (agent state).
// Long commands (capture, scan, ping, traceroute) are followed line by
// line if x allows it (see Flux).
func Nouveau(dossier string, x systeme.Executeur) Outils { return nouveau(dossier, x, nil) }

// NouveauAvecPlace is Nouveau, with the free space measured by place
// rather than on the disk: for benches that do not control their disk.
func NouveauAvecPlace(dossier string, x systeme.Executeur, place func(chemin string) (libre, total uint64, err error)) Outils {
	o := nouveau(dossier, x, nil)
	o.placeLibre = place
	return o
}

// NewLite returns the tools of a lite agent (shared host): like Nouveau,
// but the host's container and VM interfaces (agent.VirtualInterface)
// are neither captured nor scanned, and nmap's rate is capped lower
// (liteScanRate).
func NewLite(dossier string, x systeme.Executeur) Outils {
	o := nouveau(dossier, x, nil)
	o.lite = true
	o.reseaux = func() ([]netip.Prefix, error) { return reseauxFor(scannableLite) }
	o.routes = func() (bool, []netip.Prefix) { return routesFor(scannableLite) }
	return o
}

// scannableLite is scannable on a shared host: never a container or VM
// interface either.
func scannableLite(nom string) bool { return scannable(nom) && !agent.VirtualInterface(nom) }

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

// lanceur implements Outils. The functions are replaced in tests.
type lanceur struct {
	dossier     string
	x           systeme.Executeur
	flux        Flux
	lite        bool // NewLite
	interfaces  func() ([]string, error)
	reseaux     func() ([]netip.Prefix, error) // connected or routed, outside tunnels
	routes      func() (bool, []netip.Prefix)  // default route? and tunnels' networks
	mdns        func(context.Context, []netip.Addr) map[netip.Addr]identiteMDNS
	placeLibre  func(chemin string) (libre, total uint64, err error)
	serveursDNS func() []string // of the profile and fallback
	maintenant  func() time.Time

	mu            sync.Mutex
	taches        map[string]*tache
	ordre         []string // from the oldest to the most recent
	seq           int
	capture, scan string // task in progress, "" otherwise
}

// nouvelleTache records a task of type typ.
func (o *lanceur) nouvelleTache(typ string) *tache {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	t := nouvelleTache(fmt.Sprintf("%s-%d-%d", typ, o.maintenant().Unix(), o.seq), typ, o.maintenant())
	o.taches[t.r.ID] = t
	o.ordre = append(o.ordre, t.r.ID)
	for len(o.ordre) > gardees {
		if vieille := o.taches[o.ordre[0]]; vieille != nil && vieille.resultat().Fin == 0 {
			break // never a task in progress
		}
		delete(o.taches, o.ordre[0])
		o.ordre = o.ordre[1:]
	}
	return t
}

// oublier removes a task that could not start.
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

// reserver takes the single slot (capture or scan); liberer gives it
// back.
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

// Liste returns the results in memory, from the most recent to the
// oldest, then the captures and scans kept on disk that they do not
// cover.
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
