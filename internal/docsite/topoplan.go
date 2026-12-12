package docsite

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Topology layout: the trees of ConstruireTopologie placed on one plan,
// server side, in pixels. Each device is drawn once, as an absolutely
// positioned box; the tree links are orthogonal SVG paths; the devices of
// a rack sit inside a dashed frame that leads to the rack.
//
// Levels go down from the root (firewall, router, else the most linked
// device). A parent stands above its first child of the same rack, so
// that a chain inside one rack forms a column a frame can hold; otherwise
// it is centred over its children. Siblings that are all leaves stack
// along a stem (NoeudTopo.Pile). The trees of several islands stand side
// by side, their upstream ends (free text at the root) on a row above.
//
// The box heights are computed here, from the lines a node shows: the
// style sheet gives each line topoLineH and never wraps (relais.css,
// .topo-plan).
const (
	topoNodeW    = 196 // box width, as .noeud
	topoGapX     = 32  // between sibling subtrees
	topoGapTree  = 56  // between the trees of two islands
	topoGapY     = 48  // between two levels: edges and frame labels run there
	topoIndent   = 28  // stacked leaves, from their parent's left edge
	topoStem     = 14  // their stem, from the parent's left edge
	topoStackGap = 10  // between two stacked leaves
	topoMargin   = 16
	topoMarginT  = 28 // room for a frame label above the first row
	topoLineH    = 18
	topoBoxPad   = 15 // padding 6 + 7, borders 1 + 1
	topoLinkPad  = 8  // separator under the link lines: margin, padding, border
	topoBand     = 15 // horizontal edges, under the parent's row
	// Rack frames: around the boxes, the label in the top padding.
	topoFrameX, topoFrameT, topoFrameB = 10, 22, 8
)

// TopologyLayout is the plan of a site's topology.
type TopologyLayout struct {
	Width, Height int
	Nodes         []PlacedNode
	// Edges: SVG paths, one per tree link and per upstream end.
	Edges []string
	Racks []RackFrame
}

// PlacedNode is a node of a tree at its place: X, Y, its top left corner,
// H its height. Upstream: an upstream end of the root, shown above it.
type PlacedNode struct {
	NoeudTopo
	X, Y, H  int
	Upstream bool
}

// RackFrame is the dashed frame around devices of rack ID, Name; Path
// leads to the rack. A rack whose devices cannot be framed together
// without taking in another node has several frames.
type RackFrame struct {
	ID         int64
	Name, Path string
	X, Y, W, H int
}

// topoHeight returns the height of a node's box.
func topoHeight(n NoeudTopo) int {
	lignes, extra := 0, 0
	if n.Lien.Ports() != "" {
		lignes, extra = 1, topoLinkPad
		if len(n.Lien.Via) > 0 {
			lignes++
		}
	}
	if n.Texte != "" {
		return topoBoxPad + (lignes+1)*topoLineH + extra
	}
	lignes += 2 // name, type
	if n.Adresse != "" {
		lignes++
	}
	if n.Baie != "" {
		lignes++
	}
	if n.Clients > 0 {
		lignes++
	}
	lignes += 2 * len(n.Aussi) // "also linked to …", then its ports
	return topoBoxPad + lignes*topoLineH + extra
}

// topoNode is a node during the layout.
type topoNode struct {
	n       NoeudTopo
	kids    []*topoNode
	stacked bool
	niveau  int
	w       int // subtree width
	x, y, h int
}

// topoTree builds the layout tree of n at level niveau: children of the
// parent's rack first, then by rack, each group in port order.
func topoTree(n NoeudTopo, niveau int) *topoNode {
	t := &topoNode{n: n, stacked: n.Pile(), niveau: niveau, h: topoHeight(n)}
	enfants := slices.Clone(n.Enfants)
	rang := func(e NoeudTopo) (int, string) {
		switch {
		case e.Texte == "" && e.BaieID != 0 && e.BaieID == n.BaieID:
			return 0, ""
		case e.Texte == "" && e.BaieID != 0:
			return 1, strings.ToLower(e.Baie) + "\x00" + strconv.FormatInt(e.BaieID, 10)
		}
		return 2, ""
	}
	slices.SortStableFunc(enfants, func(a, b NoeudTopo) int {
		ra, ba := rang(a)
		rb, bb := rang(b)
		return cmp.Or(cmp.Compare(ra, rb), strings.Compare(ba, bb))
	})
	for _, e := range enfants {
		t.kids = append(t.kids, topoTree(e, niveau+1))
	}
	t.measure()
	return t
}

func (t *topoNode) measure() {
	switch {
	case len(t.kids) == 0:
		t.w = topoNodeW
	case t.stacked:
		t.w = topoIndent + topoNodeW
	default:
		t.w = -topoGapX
		for _, k := range t.kids {
			t.w += k.w + topoGapX
		}
		t.w = max(t.w, topoNodeW)
	}
}

// place sets the x of the subtree that starts at left.
func (t *topoNode) place(left int) {
	switch {
	case len(t.kids) == 0:
		t.x = left
	case t.stacked:
		t.x = left
		for _, k := range t.kids {
			k.x = left + topoIndent
		}
	default:
		span := -topoGapX
		for _, k := range t.kids {
			span += k.w + topoGapX
		}
		x := left + (t.w-span)/2
		for _, k := range t.kids {
			k.place(x)
			x += k.w + topoGapX
		}
		premier, dernier := t.kids[0], t.kids[len(t.kids)-1]
		t.x = (premier.x + dernier.x) / 2
		if premier.n.Texte == "" && premier.n.BaieID != 0 && premier.n.BaieID == t.n.BaieID {
			t.x = premier.x
		}
	}
}

// walk calls f on the subtree, parents first.
func (t *topoNode) walk(f func(*topoNode)) {
	f(t)
	for _, k := range t.kids {
		k.walk(f)
	}
}

// topoStackSpace returns the space between two boxes stacked one above
// the other, a above b: room for their rack frames when the rack changes.
func topoStackSpace(a, b NoeudTopo) int {
	baie := func(n NoeudTopo) int64 {
		if n.Texte != "" {
			return 0
		}
		return n.BaieID
	}
	cadres := 0
	if baie(a) != baie(b) {
		if baie(a) != 0 {
			cadres += topoFrameB
		}
		if baie(b) != 0 {
			cadres += topoFrameT
		}
	}
	return max(topoStackGap, cadres+6)
}

// LayOutTopology places the trees of a topology; racks is the address of
// the site's racks, followed by the rack's id.
func LayOutTopology(arbres []NoeudTopo, racks string) TopologyLayout {
	var l TopologyLayout
	if len(arbres) == 0 {
		return l
	}
	decale := 0
	if slices.ContainsFunc(arbres, func(a NoeudTopo) bool { return len(a.Amont) > 0 }) {
		decale = 1
	}
	var racines []*topoNode
	hauteurs := map[int]int{}
	for _, a := range arbres {
		r := topoTree(a, decale)
		racines = append(racines, r)
		r.walk(func(t *topoNode) {
			if !t.stacked {
				for _, k := range t.kids {
					hauteurs[k.niveau] = max(hauteurs[k.niveau], k.h)
				}
			}
		})
		hauteurs[r.niveau] = max(hauteurs[r.niveau], r.h)
		for _, x := range a.Amont {
			hauteurs[0] = max(hauteurs[0], topoHeight(x))
		}
	}
	haut := map[int]int{}
	y := topoMarginT
	for niveau := 0; ; niveau++ {
		h, ok := hauteurs[niveau]
		if !ok {
			break
		}
		haut[niveau] = y
		y += h + topoGapY
	}
	bande := func(niveau int) int { return haut[niveau] + hauteurs[niveau] + topoBand }
	chemin := func(x1, y1, x2, y2, yb int) string {
		if x1 == x2 {
			return fmt.Sprintf("M%d %dV%d", x1, y1, y2)
		}
		return fmt.Sprintf("M%d %dV%dH%dV%d", x1, y1, yb, x2, y2)
	}

	left := topoMargin
	for k, r := range racines {
		amont := arbres[k].Amont
		la := len(amont)*(topoNodeW+topoGapX) - topoGapX
		w := max(r.w, la)
		r.place(left + (w-r.w)/2)
		r.walk(func(t *topoNode) {
			if t.y == 0 {
				t.y = haut[t.niveau]
			}
			if t.stacked {
				y, avant := t.y+t.h, t.n
				for _, e := range t.kids {
					e.y = y + topoStackSpace(avant, e.n)
					y, avant = e.y+e.h, e.n
				}
			}
		})
		r.walk(func(t *topoNode) {
			l.Nodes = append(l.Nodes, PlacedNode{NoeudTopo: t.n, X: t.x, Y: t.y, H: t.h})
			for _, e := range t.kids {
				if t.stacked {
					sx := t.x + topoStem
					l.Edges = append(l.Edges, fmt.Sprintf("M%d %dV%dH%d", sx, t.y+t.h, e.y+e.h/2, e.x))
					continue
				}
				l.Edges = append(l.Edges, chemin(t.x+topoNodeW/2, t.y+t.h, e.x+topoNodeW/2, e.y, bande(t.niveau)))
			}
		})
		// Upstream ends: centred over the root, side by side, within the
		// tree's width.
		x := min(max(r.x+topoNodeW/2-la/2, left), left+w-la)
		for _, a := range amont {
			h := topoHeight(a)
			p := PlacedNode{NoeudTopo: a, X: x, Y: haut[0] + hauteurs[0] - h, H: h, Upstream: true}
			l.Nodes = append(l.Nodes, p)
			l.Edges = append(l.Edges, chemin(p.X+topoNodeW/2, p.Y+p.H, r.x+topoNodeW/2, r.y, bande(0)))
			x += topoNodeW + topoGapX
		}
		left += w + topoGapTree
	}
	l.Racks = topoFrames(l.Nodes, racks)
	for _, n := range l.Nodes {
		l.Width = max(l.Width, n.X+topoNodeW+topoMargin)
		l.Height = max(l.Height, n.Y+n.H+topoMargin)
	}
	for _, c := range l.Racks {
		l.Width = max(l.Width, c.X+c.W+topoMargin)
		l.Height = max(l.Height, c.Y+c.H+topoMargin)
	}
	return l
}

// topoFrames frames the devices of each rack, rack by rack in name order:
// a device joins the first frame of its rack that, grown to take it in,
// overlaps neither another node nor an earlier frame; failing that, it
// starts a new frame.
func topoFrames(nodes []PlacedNode, racks string) []RackFrame {
	type boite struct{ x, y, w, h int }
	chevauche := func(a, b boite) bool {
		return a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h
	}
	parBaie := map[int64][]int{}
	var baies []int64
	for k, n := range nodes {
		if n.Texte != "" || n.BaieID == 0 {
			continue
		}
		if parBaie[n.BaieID] == nil {
			baies = append(baies, n.BaieID)
		}
		parBaie[n.BaieID] = append(parBaie[n.BaieID], k)
	}
	nom := func(id int64) string { return nodes[parBaie[id][0]].Baie }
	slices.SortFunc(baies, func(a, b int64) int {
		return cmp.Or(strings.Compare(strings.ToLower(nom(a)), strings.ToLower(nom(b))), cmp.Compare(a, b))
	})
	var cadres []RackFrame
	for _, id := range baies {
		membres := parBaie[id]
		slices.SortStableFunc(membres, func(a, b int) int {
			return cmp.Or(cmp.Compare(nodes[a].Y, nodes[b].Y), cmp.Compare(nodes[a].X, nodes[b].X))
		})
		var groupes []boite
		autour := func(g boite) boite {
			return boite{g.x - topoFrameX, g.y - topoFrameT, g.w + 2*topoFrameX, g.h + topoFrameT + topoFrameB}
		}
		// libre: frame g, grown from group i (-1: a new one), overlaps no
		// other node, no earlier frame and no other frame of this rack.
		libre := func(g boite, i int) bool {
			c := autour(g)
			for _, n := range nodes {
				if (n.Texte != "" || n.BaieID != id) && chevauche(c, boite{n.X, n.Y, topoNodeW, n.H}) {
					return false
				}
			}
			for _, f := range cadres {
				if chevauche(c, boite{f.X, f.Y, f.W, f.H}) {
					return false
				}
			}
			for j, o := range groupes {
				if j != i && chevauche(c, autour(o)) {
					return false
				}
			}
			return true
		}
		for _, k := range membres {
			n := nodes[k]
			b := boite{n.X, n.Y, topoNodeW, n.H}
			pris := false
			for i, g := range groupes {
				x1, y1 := min(g.x, b.x), min(g.y, b.y)
				u := boite{x1, y1, max(g.x+g.w, b.x+b.w) - x1, max(g.y+g.h, b.y+b.h) - y1}
				if libre(u, i) {
					groupes[i], pris = u, true
					break
				}
			}
			if !pris {
				groupes = append(groupes, b)
			}
		}
		for _, g := range groupes {
			c := autour(g)
			cadres = append(cadres, RackFrame{ID: id, Name: nom(id), Path: racks + strconv.FormatInt(id, 10), X: c.x, Y: c.y, W: c.w, H: c.h})
		}
	}
	return cadres
}
