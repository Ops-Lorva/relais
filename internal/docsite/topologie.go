package docsite

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
)

// TypesInfra: the device types that form the site's infrastructure, nodes
// of the topology. A patch panel is passed through; every other device
// is a client, counted on the device that carries it.
var TypesInfra = []string{"pare-feu", "routeur", "switch", "borne"}

// Topologie is a site's infrastructure as told by the "Branché sur" links
// of its ports: one tree per island of linked devices, then the
// infrastructure devices without any link.
type Topologie struct {
	Arbres   []NoeudTopo
	SansLien []Equipement
}

// Vide says that no infrastructure link is documented.
func (t Topologie) Vide() bool { return len(t.Arbres) == 0 }

// TypesClientsTopo: the infrastructure types that the Topologie tab shows
// as clients, hidden with them by default (SansClients). Only the tab: the
// topology itself (MCP, counts) keeps them as infrastructure.
var TypesClientsTopo = []string{"borne"}

// SansClients returns the topology as the tab shows it by default: the
// clients' counts set to zero, the access points (TypesClientsTopo) left
// out with the links that name them, unless one leads to other
// infrastructure, which then stays with it. t is not changed.
func (t Topologie) SansClients() Topologie {
	client := func(e Equipement) bool { return e.ID != 0 && slices.Contains(TypesClientsTopo, e.Type) }
	caches := map[int64]bool{}
	var elaguer func(n NoeudTopo) (NoeudTopo, bool)
	elaguer = func(n NoeudTopo) (NoeudTopo, bool) {
		n.Clients = 0
		var enfants []NoeudTopo
		for _, e := range n.Enfants {
			if x, ok := elaguer(e); ok {
				enfants = append(enfants, x)
			}
		}
		n.Enfants = enfants
		if client(n.Equipement) && n.Texte == "" && !slices.ContainsFunc(enfants, func(e NoeudTopo) bool { return e.Texte == "" }) {
			caches[n.ID] = true
			return n, false
		}
		return n, true
	}
	var x Topologie
	for _, a := range t.Arbres {
		if n, ok := elaguer(a); ok {
			x.Arbres = append(x.Arbres, n)
		}
	}
	var aussi func(n *NoeudTopo)
	aussi = func(n *NoeudTopo) {
		n.Aussi = slices.DeleteFunc(slices.Clone(n.Aussi), func(l LienTopo) bool { return caches[l.VersID] })
		for k := range n.Enfants {
			aussi(&n.Enfants[k])
		}
	}
	for k := range x.Arbres {
		aussi(&x.Arbres[k])
	}
	for _, e := range t.SansLien {
		if !client(e) {
			x.SansLien = append(x.SansLien, e)
		}
	}
	return x
}

// NoeudTopo is a node of a tree: an infrastructure device, or an end
// named by free text (Texte, without a device). Lien: the one that
// connects it to its parent; Clients: the clients plugged into it; Amont:
// at the root, its named ends, shown above it; Aussi: its links outside
// the tree (cycle, double link). Chemin: its sheet, set by the page.
type NoeudTopo struct {
	Equipement
	Texte   string
	Lien    LienTopo
	Clients int
	Amont   []NoeudTopo
	Aussi   []LienTopo
	Enfants []NoeudTopo
	Chemin  string
}

// Pile says that the node's children are shown one below the other: there
// are at least two, and none has a child.
func (n NoeudTopo) Pile() bool {
	return len(n.Enfants) > 1 && !slices.ContainsFunc(n.Enfants, func(e NoeudTopo) bool { return len(e.Enfants) > 0 })
}

// LienTopo is a link between two nodes: Haut, the port on the parent's
// side (or on the Vers side for a secondary link), Bas, the port on the
// node's side; 0 for a named end. Via: the panels crossed, from top to
// bottom; Support: that of the first panel port that has one; Connecteur:
// that of the top port, failing that of the bottom one.
type LienTopo struct {
	Haut, Bas           int
	Via                 []string
	Support, Connecteur string
	// Vers, VersID: the other device of a secondary link.
	Vers   string
	VersID int64
}

// Ports returns the link's ports: "24 ↔ 1", or the single port of a
// device facing a named end.
func (l LienTopo) Ports() string {
	switch {
	case l.Haut != 0 && l.Bas != 0:
		return strconv.Itoa(l.Haut) + " ↔ " + strconv.Itoa(l.Bas)
	case l.Haut != 0:
		return strconv.Itoa(l.Haut)
	case l.Bas != 0:
		return strconv.Itoa(l.Bas)
	}
	return ""
}

// Panneaux returns the panels crossed, in sequence.
func (l LienTopo) Panneaux() string { return strings.Join(l.Via, ", ") }

// arete is a link between two infrastructure devices, seen from A.
type arete struct {
	A, B                int64
	PortA, PortB        int
	Via                 []string
	Support, Connecteur string
}

// depuis returns the link seen from device id: Haut on its side.
func (a arete) depuis(id int64) LienTopo {
	l := LienTopo{Haut: a.PortA, Bas: a.PortB, Via: slices.Clone(a.Via), Support: a.Support, Connecteur: a.Connecteur}
	if id == a.B {
		l.Haut, l.Bas = a.PortB, a.PortA
		slices.Reverse(l.Via)
	}
	return l
}

func (a arete) autre(id int64) int64 {
	if id == a.A {
		return a.B
	}
	return a.A
}

func (a arete) port(id int64) int {
	if id == a.A {
		return a.PortA
	}
	return a.PortB
}

// rangRacine ranks the root candidates: firewall, then router, then the
// rest.
func rangRacine(typ string) int {
	switch typ {
	case "pare-feu":
		return 0
	case "routeur":
		return 1
	}
	return 2
}

// ConstruireTopologie deduces the topology from the site's devices and
// their ports (per device, in order, as PortsDe returns them).
//
// Each front port of an infrastructure device is followed: through a
// panel, it comes out through the other side of the same port, through as
// many panels as needed. The end is an infrastructure device (a link), a
// client (counted), or free text (a named end).
//
// Root of each island: a firewall if there is one, otherwise a router,
// otherwise the most linked device; on a tie, the most linked, then the
// name. The tree is walked breadth-first, ports in order: a device
// already placed is not taken again, the extra link becomes secondary,
// shown on whichever of the two comes later. The root's named ends are
// upstream, those of the others are leaves. The trees follow each other
// by root (firewall, router, other), then from largest to smallest.
func ConstruireTopologie(equipements []Equipement, ports map[int64][]Port) Topologie {
	parID := map[int64]Equipement{}
	for _, e := range equipements {
		parID[e.ID] = e
	}
	infra := func(id int64) bool {
		e, ok := parID[id]
		return ok && slices.Contains(TypesInfra, e.Type)
	}
	noms := nomsUniques(equipements)
	var aretes []arete
	vues := map[[4]int64]bool{}
	clients := map[int64]map[int64]bool{}
	textes := map[int64][]NoeudTopo{}
	for _, e := range equipements {
		if !infra(e.ID) {
			continue
		}
		for _, p := range ports[e.ID] {
			if p.Avant.Vide() {
				continue
			}
			bout, via, support := suivre(p.Avant, parID, ports, noms)
			if bout.ID != 0 && bout.Port == 0 {
				bout.Port = portVers(ports[bout.ID], e.ID, p.Numero)
			}
			switch {
			case bout.Texte != "":
				textes[e.ID] = append(textes[e.ID], NoeudTopo{Texte: bout.Texte,
					Lien: LienTopo{Haut: p.Numero, Via: via, Support: support, Connecteur: p.Connecteur}})
			case bout.ID == 0 || bout.ID == e.ID:
			case infra(bout.ID):
				cle := [4]int64{e.ID, int64(p.Numero), bout.ID, int64(bout.Port)}
				if cle[0] > cle[2] || (cle[0] == cle[2] && cle[1] > cle[3]) {
					cle = [4]int64{cle[2], cle[3], cle[0], cle[1]}
				}
				if vues[cle] {
					continue
				}
				vues[cle] = true
				a := arete{A: e.ID, B: bout.ID, PortA: p.Numero, PortB: bout.Port, Via: via, Support: support, Connecteur: p.Connecteur}
				if a.Connecteur == "" && bout.Port >= 1 && bout.Port <= len(ports[bout.ID]) {
					a.Connecteur = ports[bout.ID][bout.Port-1].Connecteur
				}
				aretes = append(aretes, a)
			default:
				if clients[e.ID] == nil {
					clients[e.ID] = map[int64]bool{}
				}
				clients[e.ID][bout.ID] = true
			}
		}
	}

	// The links of each device, by port then by the name on the other end.
	liens := map[int64][]int{}
	for k, a := range aretes {
		liens[a.A] = append(liens[a.A], k)
		liens[a.B] = append(liens[a.B], k)
	}
	for id, l := range liens {
		slices.SortStableFunc(l, func(x, y int) int {
			return cmp.Or(cmp.Compare(aretes[x].port(id), aretes[y].port(id)),
				strings.Compare(strings.ToLower(parID[aretes[x].autre(id)].Nom), strings.ToLower(parID[aretes[y].autre(id)].Nom)))
		})
	}

	var t Topologie
	place := map[int64]bool{}
	for _, e := range equipements {
		if !infra(e.ID) || place[e.ID] {
			continue
		}
		if len(liens[e.ID]) == 0 && len(textes[e.ID]) == 0 && len(clients[e.ID]) == 0 {
			t.SansLien = append(t.SansLien, e)
			continue
		}
		// The island of e, then its root.
		ilot := []int64{e.ID}
		place[e.ID] = true
		for k := 0; k < len(ilot); k++ {
			for _, x := range liens[ilot[k]] {
				if v := aretes[x].autre(ilot[k]); !place[v] {
					place[v] = true
					ilot = append(ilot, v)
				}
			}
		}
		racine := slices.MinFunc(ilot, func(x, y int64) int {
			a, b := parID[x], parID[y]
			return cmp.Or(cmp.Compare(rangRacine(a.Type), rangRacine(b.Type)), cmp.Compare(len(liens[y]), len(liens[x])),
				strings.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)), cmp.Compare(a.ID, b.ID))
		})
		t.Arbres = append(t.Arbres, arbre(racine, parID, aretes, liens, clients, textes))
	}
	taille := map[int64]int{}
	for _, a := range t.Arbres {
		taille[a.ID] = compterArbre(a)
	}
	slices.SortStableFunc(t.Arbres, func(a, b NoeudTopo) int {
		return cmp.Or(cmp.Compare(rangRacine(a.Type), rangRacine(b.Type)), cmp.Compare(taille[b.ID], taille[a.ID]),
			strings.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)))
	})
	return t
}

// arbre returns the tree rooted at id, walked breadth-first.
func arbre(racine int64, parID map[int64]Equipement, aretes []arete, liens map[int64][]int,
	clients map[int64]map[int64]bool, textes map[int64][]NoeudTopo) NoeudTopo {
	ordre := map[int64]int{racine: 0}
	parent := map[int64]LienTopo{}
	enfants := map[int64][]int64{}
	aussi := map[int64][]LienTopo{}
	pris := make([]bool, len(aretes))
	file := []int64{racine}
	for k := 0; k < len(file); k++ {
		u := file[k]
		for _, x := range liens[u] {
			if pris[x] {
				continue
			}
			pris[x] = true
			v := aretes[x].autre(u)
			if _, vu := ordre[v]; !vu {
				ordre[v] = len(file)
				file = append(file, v)
				parent[v] = aretes[x].depuis(u)
				enfants[u] = append(enfants[u], v)
				continue
			}
			// Secondary link, on whichever of the two comes later.
			ici, la := v, u
			if ordre[u] > ordre[v] {
				ici, la = u, v
			}
			l := aretes[x].depuis(la)
			l.Vers, l.VersID = parID[la].Nom, la
			aussi[ici] = append(aussi[ici], l)
		}
	}
	var noeud func(id int64) NoeudTopo
	noeud = func(id int64) NoeudTopo {
		n := NoeudTopo{Equipement: parID[id], Lien: parent[id], Clients: len(clients[id]), Aussi: aussi[id]}
		for _, v := range enfants[id] {
			n.Enfants = append(n.Enfants, noeud(v))
		}
		if id == racine {
			for _, x := range textes[id] {
				x.Lien.Haut, x.Lien.Bas = 0, x.Lien.Haut
				slices.Reverse(x.Lien.Via)
				n.Amont = append(n.Amont, x)
			}
		} else {
			n.Enfants = append(n.Enfants, textes[id]...)
		}
		slices.SortStableFunc(n.Enfants, func(a, b NoeudTopo) int { return cmp.Compare(a.Lien.Haut, b.Lien.Haut) })
		return n
	}
	return noeud(racine)
}

func compterArbre(n NoeudTopo) int {
	k := 1
	for _, e := range n.Enfants {
		k += compterArbre(e)
	}
	return k
}

// bout is where a followed link leads: a port of a device that is not a
// panel, free text, or nothing (zero ID and empty Texte).
type bout struct {
	ID    int64
	Port  int
	Texte string
}

// nomsUniques maps the lower-case name of each device to its id, for the
// names that a single device of the site carries.
func nomsUniques(equipements []Equipement) map[string]int64 {
	noms := map[string]int64{}
	for _, e := range equipements {
		cle := strings.ToLower(strings.TrimSpace(e.Nom))
		if _, deja := noms[cle]; deja {
			noms[cle] = 0
		} else {
			noms[cle] = e.ID
		}
	}
	return noms
}

// lienNomme reads free text that names a device of the site, alone or
// followed by one of its port numbers ("sw-core-01 1"): typed before
// that device's sheet existed, it stayed text, yet it means that device
// (front side; port 0 when not given, 1 for a single-port device). ok is
// false for any other text.
func lienNomme(texte string, noms map[string]int64, parID map[int64]Equipement, ports map[int64][]Port) (Lien, bool) {
	texte = strings.ToLower(strings.TrimSpace(texte))
	port := 0
	id := noms[texte]
	if id == 0 {
		i := strings.LastIndexByte(texte, ' ')
		if i < 0 {
			return Lien{}, false
		}
		n, err := strconv.Atoi(texte[i+1:])
		if err != nil {
			return Lien{}, false
		}
		id, port = noms[strings.TrimSpace(texte[:i])], n
		if id == 0 || n < 1 || n > len(ports[id]) {
			return Lien{}, false
		}
	}
	if port == 0 && parID[id].Ports == 1 {
		port = 1
	}
	return Lien{ID: id, Port: port, Face: FaceAvant}, true
}

// portVers returns the front port of a device's ports that is plugged
// straight into port n of device id, 0 if none: the port of a link named
// by text without its port.
func portVers(ports []Port, id int64, n int) int {
	for _, p := range ports {
		if p.Avant.ID == id && p.Avant.Port == n {
			return p.Numero
		}
	}
	return 0
}

// suivre follows link l through the panels: entering through one side of
// a panel port, it comes out through the other side of the same port.
// Free text that names a device of the site is followed as that device
// (lienNomme). Returns the end, the panels crossed and the first medium
// met. A panel passed twice, an unknown port or an empty side stop it:
// nothing.
func suivre(l Lien, parID map[int64]Equipement, ports map[int64][]Port, noms map[string]int64) (bout, []string, string) {
	var via []string
	support := ""
	passe := map[[2]int64]bool{}
	for {
		if l.ID == 0 {
			if x, ok := lienNomme(l.Texte, noms, parID, ports); ok {
				l = x
				continue
			}
			return bout{Texte: strings.TrimSpace(l.Texte)}, via, support
		}
		e, ok := parID[l.ID]
		if !ok {
			return bout{}, via, support
		}
		if e.Type != "panneau" {
			return bout{ID: e.ID, Port: l.Port}, via, support
		}
		face := int64(0)
		if l.Face == FaceArriere {
			face = 1
		}
		cle := [2]int64{e.ID, int64(l.Port)*2 + face}
		if passe[cle] || l.Port < 1 || l.Port > len(ports[e.ID]) {
			return bout{}, via, support
		}
		passe[cle] = true
		if len(via) == 0 || via[len(via)-1] != e.Nom {
			via = append(via, e.Nom)
		}
		p := ports[e.ID][l.Port-1]
		if support == "" {
			support = p.Support
		}
		if face == 1 {
			l = p.Avant
		} else {
			l = p.Arriere
		}
	}
}

// TopologieDuSite reads the site's devices and their ports, and builds
// the topology from them.
func TopologieDuSite(ctx context.Context, d *app.Deps, siteID int64) (Topologie, error) {
	l, err := Equipements(ctx, d, siteID)
	if err != nil {
		return Topologie{}, err
	}
	ports := map[int64][]Port{}
	for _, e := range l {
		if e.Ports == 0 {
			continue
		}
		if ports[e.ID], err = PortsDe(ctx, d, e); err != nil {
			return Topologie{}, err
		}
	}
	return ConstruireTopologie(l, ports), nil
}

// CheminTopologie returns the address of the site's Topologie tab.
func (s site) CheminTopologie() string {
	return "/sites/" + strconv.FormatInt(s.ID, 10) + "/topology"
}

type topologieDonnees struct {
	Tete fiche.TeteSite
	Site site
	Topo Topologie
	Plan TopologyLayout
	// Clients: shown (?clients=1); Bascule: the address that flips them,
	// empty on a site without any link.
	Clients bool
	Bascule string
}

// topologiePage returns the site's topology, read by anyone who sees its
// devices.
func topologiePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	topo, err := TopologieDuSite(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	x := topologieDonnees{Site: s, Topo: topo, Clients: r.URL.Query().Get("clients") == "1"}
	if !topo.Vide() || len(topo.SansLien) > 0 {
		x.Bascule = s.CheminTopologie()
	}
	if !x.Clients {
		x.Topo = topo.SansClients()
		if x.Bascule != "" {
			x.Bascule += "?clients=1"
		}
	}
	for k := range x.Topo.Arbres {
		poserChemins(&x.Topo.Arbres[k], s.CheminEquipements()+"/")
	}
	x.Plan = LayOutTopology(x.Topo.Arbres, s.CheminBaies()+"/")
	afficherFormulaire(w, r, d, "topologie", s.Nom, s, func(t fiche.TeteSite) any {
		t.Onglet = "topology"
		x.Tete = t
		return x
	}, nil)
}

// poserChemins gives each device of the tree the address of its sheet.
func poserChemins(n *NoeudTopo, base string) {
	if n.ID != 0 {
		n.Chemin = base + strconv.FormatInt(n.ID, 10)
	}
	for k := range n.Enfants {
		poserChemins(&n.Enfants[k], base)
	}
}
