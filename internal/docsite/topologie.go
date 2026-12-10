package docsite

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
)

// TypesInfra : les types d'équipement qui forment l'infrastructure du
// site, nœuds de la topologie. Un panneau de brassage se traverse ; tout
// autre équipement est un client, compté sur l'équipement qui le porte.
var TypesInfra = []string{"pare-feu", "routeur", "switch", "borne"}

// Topologie est l'infrastructure d'un site telle que la disent les liens
// « Branché sur » de ses ports : un arbre par îlot d'équipements reliés,
// puis les équipements d'infrastructure sans aucun lien.
type Topologie struct {
	Arbres   []NoeudTopo
	SansLien []Equipement
}

// Vide dit qu'aucun lien d'infrastructure n'est documenté.
func (t Topologie) Vide() bool { return len(t.Arbres) == 0 }

// NoeudTopo est un nœud d'un arbre : un équipement d'infrastructure, ou
// une extrémité nommée par un texte libre (Texte, sans équipement). Lien :
// celui qui le relie à son parent ; Clients : les clients qui y sont
// branchés ; Amont : à la racine, ses extrémités nommées, montrées
// au-dessus d'elle ; Aussi : ses liens hors de l'arbre (cycle, double
// liaison). Chemin : sa fiche, posé par la page.
type NoeudTopo struct {
	Equipement
	Texte   string
	Lien    LienTopo
	Clients int
	// Branches : ces clients, par port, avec leur fiche.
	Branches []ClientTopo
	Amont    []NoeudTopo
	Aussi    []LienTopo
	Enfants  []NoeudTopo
	Chemin   string
}

// ClientTopo est un client branché sur un nœud : le port du nœud, le nom
// et la fiche du client.
type ClientTopo struct {
	Port   int
	ID     int64
	Nom    string
	Chemin string
}

// Pile dit que les enfants du nœud se montrent les uns sous les autres :
// ils sont au moins deux, et aucun n'a d'enfant.
func (n NoeudTopo) Pile() bool {
	return len(n.Enfants) > 1 && !slices.ContainsFunc(n.Enfants, func(e NoeudTopo) bool { return len(e.Enfants) > 0 })
}

// LienTopo est un lien entre deux nœuds : Haut, le port côté parent (ou
// côté Vers pour un lien secondaire), Bas, le port côté nœud ; 0 pour une
// extrémité nommée. Via : les panneaux traversés, du haut vers le bas ;
// Support : celui du premier port de panneau qui en a un ; Connecteur :
// celui du port du haut, à défaut du bas.
type LienTopo struct {
	Haut, Bas           int
	Via                 []string
	Support, Connecteur string
	// Vers, VersID : l'autre équipement d'un lien secondaire.
	Vers   string
	VersID int64
}

// Ports rend les ports du lien : « 24 ↔ 1 », ou le seul port d'un
// équipement face à une extrémité nommée.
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

// Panneaux rend les panneaux traversés, à la suite.
func (l LienTopo) Panneaux() string { return strings.Join(l.Via, ", ") }

// arete est un lien entre deux équipements d'infrastructure, vu depuis A.
type arete struct {
	A, B                int64
	PortA, PortB        int
	Via                 []string
	Support, Connecteur string
}

// depuis rend le lien vu depuis l'équipement id : Haut de son côté.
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

// rangRacine classe les candidats à la racine : pare-feu, puis routeur,
// puis le reste.
func rangRacine(typ string) int {
	switch typ {
	case "pare-feu":
		return 0
	case "routeur":
		return 1
	}
	return 2
}

// ConstruireTopologie déduit la topologie des équipements du site et de
// leurs ports (par équipement, dans l'ordre, comme PortsDe les rend).
//
// Chaque port avant d'un équipement d'infrastructure est suivi : à
// travers un panneau, on ressort par l'autre face du même port, autant de
// panneaux que nécessaire. Le bout est un équipement d'infrastructure (un
// lien), un client (compté), ou un texte libre (une extrémité nommée).
//
// Racine de chaque îlot : un pare-feu s'il y en a, sinon un routeur, sinon
// l'équipement le plus relié ; à égalité, le plus relié, puis le nom.
// L'arbre se parcourt en largeur, ports dans l'ordre : un équipement déjà
// placé n'est pas repris, le lien en trop devient secondaire, montré sur
// celui des deux qui vient le plus tard. Les extrémités nommées de la
// racine sont en amont, celles des autres des feuilles. Les arbres se
// suivent par racine (pare-feu, routeur, autre), puis du plus grand au
// plus petit.
func ConstruireTopologie(equipements []Equipement, ports map[int64][]Port) Topologie {
	parID := map[int64]Equipement{}
	for _, e := range equipements {
		parID[e.ID] = e
	}
	infra := func(id int64) bool {
		e, ok := parID[id]
		return ok && slices.Contains(TypesInfra, e.Type)
	}
	var aretes []arete
	vues := map[[4]int64]bool{}
	clients := map[int64]map[int64]bool{}
	branches := map[int64][]ClientTopo{}
	textes := map[int64][]NoeudTopo{}
	for _, e := range equipements {
		if !infra(e.ID) {
			continue
		}
		for _, p := range ports[e.ID] {
			if p.Avant.Vide() {
				continue
			}
			bout, via, support := suivre(p.Avant, parID, ports)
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
				if !clients[e.ID][bout.ID] {
					branches[e.ID] = append(branches[e.ID], ClientTopo{Port: p.Numero, ID: bout.ID, Nom: parID[bout.ID].Nom})
				}
				clients[e.ID][bout.ID] = true
			}
		}
	}

	// Les liens de chaque équipement, par port puis par nom en face.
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
		// L'îlot de e, puis sa racine.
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
		t.Arbres = append(t.Arbres, arbre(racine, parID, aretes, liens, clients, branches, textes))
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

// arbre rend l'arbre de racine id, parcouru en largeur.
func arbre(racine int64, parID map[int64]Equipement, aretes []arete, liens map[int64][]int,
	clients map[int64]map[int64]bool, branches map[int64][]ClientTopo, textes map[int64][]NoeudTopo) NoeudTopo {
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
			// Lien secondaire, sur celui des deux qui vient le plus tard.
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
		n := NoeudTopo{Equipement: parID[id], Lien: parent[id], Clients: len(clients[id]), Branches: branches[id], Aussi: aussi[id]}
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

// bout est là où mène un lien suivi : un port d'un équipement qui n'est
// pas un panneau, un texte libre, ou rien (ID nul et Texte vide).
type bout struct {
	ID    int64
	Port  int
	Texte string
}

// suivre suit le lien l à travers les panneaux : entré par une face d'un
// port de panneau, on ressort par l'autre face du même port. Rend le bout,
// les panneaux traversés et le premier support rencontré. Un panneau
// repassé, un port inconnu ou une face vide arrêtent : rien.
func suivre(l Lien, parID map[int64]Equipement, ports map[int64][]Port) (bout, []string, string) {
	var via []string
	support := ""
	passe := map[[2]int64]bool{}
	for {
		if l.ID == 0 {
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

// CheminTopologie rend l'adresse de l'onglet Topologie du site.
func (s site) CheminTopologie() string {
	return "/sites/" + strconv.FormatInt(s.ID, 10) + "/topology"
}

type topologieDonnees struct {
	Tete fiche.TeteSite
	Site site
	Topo Topologie
}

// topologiePage rend la topologie du site, lue par quiconque en voit les
// équipements.
func topologiePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	l, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ports := map[int64][]Port{}
	for _, e := range l {
		if e.Ports == 0 {
			continue
		}
		if ports[e.ID], err = PortsDe(ctx, d, e); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	x := topologieDonnees{Site: s, Topo: ConstruireTopologie(l, ports)}
	for k := range x.Topo.Arbres {
		poserChemins(&x.Topo.Arbres[k], s.CheminEquipements()+"/")
	}
	afficherFormulaire(w, r, d, "topologie", s.Nom, s, func(t fiche.TeteSite) any {
		t.Onglet = "topology"
		x.Tete = t
		return x
	}, nil)
}

// poserChemins donne à chaque équipement de l'arbre l'adresse de sa fiche.
func poserChemins(n *NoeudTopo, base string) {
	if n.ID != 0 {
		n.Chemin = base + strconv.FormatInt(n.ID, 10)
		for k := range n.Branches {
			n.Branches[k].Chemin = base + strconv.FormatInt(n.Branches[k].ID, 10)
		}
	}
	for k := range n.Enfants {
		poserChemins(&n.Enfants[k], base)
	}
}
