package docsite

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
)

// Topology layout: the trees of ConstruireTopologie placed on one plan,
// server side, in pixels. Each device is drawn once, as an absolutely
// positioned box; the links are orthogonal SVG paths.
//
// The racks stand side by side on one row, in the order the walk from the
// root meets them, their dashed frames starting on the same line; inside
// a frame the devices of the rack stack from upstream to downstream, a
// device linked to the one above it in the same rack indented under it
// along a stem. The rest finds its place around the racks:
//   - upstream, above the racks: the root's named ends and the devices
//     outside any rack that lead to a rack;
//   - below a rack's column: the devices outside any rack plugged, through
//     others outside any rack, into a device of that rack;
//   - in a last column, from the top of the racks' row: the devices
//     linked to no rack at all.
//
// The links between columns run in gutters between the columns and in two
// bands, above and below the racks' row, each on its own lane so that two
// links never merge. Below a rack and in the last column the devices form
// trees, children centred under their parent, sibling leaves stacked along
// a stem.
//
// The box heights are computed here, from the lines a node shows: the
// style sheet gives each line topoLineH and never wraps (relais.css,
// .topo-plan).
const (
	topoNodeW    = 196 // box width, as .noeud
	topoGapX     = 32  // between sibling subtrees, between columns
	topoGapY     = 48  // between two rows
	topoIndent   = 28  // a child stacked under its parent, from its left edge
	topoStem     = 14  // the parent's stem, from its left edge
	topoStackGap = 10  // between two stacked boxes
	topoMargin   = 16
	topoLineH    = 18
	topoBoxPad   = 15 // padding 6 + 7, borders 1 + 1
	topoLinkPad  = 8  // separator under the link lines: margin, padding, border
	topoBand     = 15 // first lane of a band, from the row above it
	topoLane     = 6  // between two lanes
	topoGutter   = 16 // first lane of a gutter, from the column on its left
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

// RackFrame is the dashed frame around the devices of rack ID, Name; Path
// leads to the rack.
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

// Places of a node on the plan.
const (
	placeRack  = iota // in its rack's frame
	placeUp           // above the racks
	placeBelow        // below the column of its nearest racked ancestor
	placeFree         // in the last column
)

// topoNode is a node during the layout.
type topoNode struct {
	n      NoeudTopo
	parent *topoNode
	kids   []*topoNode
	place  int
	col    int // column: its rack's, or that of its nearest racked ancestor
	// In a rack: its indent level; under its parent in the same rack.
	depth  int
	nested bool
	// Below a rack and in the last column: subtree width, row, stacked
	// children.
	w, row  int
	stacked bool
	// Upstream: its row; an upstream end of root amontDe.
	upRow   int
	amontDe *topoNode
	x, y, h int
}

func (t *topoNode) cx() int     { return t.x + topoNodeW/2 }
func (t *topoNode) bottom() int { return t.y + t.h }
func (t *topoNode) mid() int    { return t.y + t.h/2 }

func (t *topoNode) racked() bool { return t.n.Texte == "" && t.n.BaieID != 0 }

// treeKids returns the children laid out as a tree with t: those of the
// same place (below a rack, in the last column).
func (t *topoNode) treeKids() []*topoNode {
	var l []*topoNode
	for _, k := range t.kids {
		if k.place == t.place {
			l = append(l, k)
		}
	}
	return l
}

func (t *topoNode) measure() {
	kids := t.treeKids()
	t.stacked = len(kids) > 1
	for _, k := range kids {
		k.row = t.row + 1
		k.measure()
		if len(k.treeKids()) > 0 {
			t.stacked = false
		}
	}
	switch {
	case len(kids) == 0:
		t.w = topoNodeW
	case t.stacked:
		t.w = topoIndent + topoNodeW
	default:
		t.w = -topoGapX
		for _, k := range kids {
			t.w += k.w + topoGapX
		}
		t.w = max(t.w, topoNodeW)
	}
}

// arrange sets the x of the subtree that starts at left.
func (t *topoNode) arrange(left int) {
	kids := t.treeKids()
	switch {
	case len(kids) == 0:
		t.x = left
	case t.stacked:
		t.x = left
		for _, k := range kids {
			k.x = left + topoIndent
		}
	default:
		span := -topoGapX
		for _, k := range kids {
			span += k.w + topoGapX
		}
		x := left + (t.w-span)/2
		for _, k := range kids {
			k.arrange(x)
			x += k.w + topoGapX
		}
		t.x = (kids[0].x + kids[len(kids)-1].x) / 2
	}
}

// walk calls f on the tree, parents first.
func (t *topoNode) walk(f func(*topoNode)) {
	f(t)
	for _, k := range t.kids {
		k.walk(f)
	}
}

// column is a rack's column (rack != 0) or the last one.
type column struct {
	rack    int64
	name    string
	members []*topoNode // stack order
	below   []*topoNode // roots of the trees under the rack, or of the last column
	frameW  int
	frameH  int
	x, w    int
	rows    map[int]int // row heights of its trees
}

// lanes hands out the lanes of the gutters or of a band, in order: one
// per source and gutter, so that the links of one box fan out from one
// line and those of two boxes never merge.
type lanes struct {
	idx map[laneKey]int
	n   map[int]int
}

type laneKey struct {
	slot int
	src  *topoNode
}

func newLanes() *lanes { return &lanes{idx: map[laneKey]int{}, n: map[int]int{}} }

func (l *lanes) take(slot int, src *topoNode) int {
	k := laneKey{slot, src}
	if i, ok := l.idx[k]; ok {
		return i
	}
	i := l.n[slot]
	l.n[slot]++
	l.idx[k] = i
	return i
}

// LayOutTopology places the trees of a topology; racks is the address of
// the site's racks, followed by the rack's id.
func LayOutTopology(arbres []NoeudTopo, racks string) TopologyLayout {
	var l TopologyLayout
	if len(arbres) == 0 {
		return l
	}
	var all, roots, amonts []*topoNode
	var build func(n NoeudTopo, parent *topoNode) *topoNode
	build = func(n NoeudTopo, parent *topoNode) *topoNode {
		t := &topoNode{n: n, parent: parent, h: topoHeight(n)}
		all = append(all, t)
		for _, e := range n.Enfants {
			t.kids = append(t.kids, build(e, t))
		}
		return t
	}
	for _, a := range arbres {
		r := build(a, nil)
		roots = append(roots, r)
		for _, x := range a.Amont {
			amonts = append(amonts, &topoNode{n: x, amontDe: r, h: topoHeight(x)})
		}
	}

	// Places and columns, in the order of the walk.
	versBaie := map[*topoNode]bool{}
	var mene func(t *topoNode) bool
	mene = func(t *topoNode) bool {
		v := t.racked()
		for _, k := range t.kids {
			v = mene(k) || v
		}
		versBaie[t] = v
		return v
	}
	for _, r := range roots {
		mene(r)
	}
	var cols []*column
	colDe := map[int64]int{}
	var classer func(t *topoNode, baie *topoNode, prof int)
	classer = func(t *topoNode, baie *topoNode, prof int) {
		switch {
		case t.racked():
			k, ok := colDe[t.n.BaieID]
			if !ok {
				k = len(cols)
				colDe[t.n.BaieID] = k
				cols = append(cols, &column{rack: t.n.BaieID, name: t.n.Baie})
			}
			t.place, t.col, baie = placeRack, k, t
		case baie != nil:
			t.place, t.col = placeBelow, baie.col
		case versBaie[t]:
			t.place, t.upRow = placeUp, 1+prof
		default:
			t.place = placeFree
		}
		for _, k := range t.kids {
			classer(k, baie, prof+1)
		}
	}
	for _, r := range roots {
		classer(r, nil, 0)
	}
	libre := &column{}
	for _, t := range all {
		if t.place == placeFree {
			t.col = len(cols)
		}
	}

	// Stacks: each rack's devices from upstream to downstream, a child of
	// the same rack right under its parent.
	var empiler func(t *topoNode, c *column, depth int)
	empiler = func(t *topoNode, c *column, depth int) {
		t.depth = depth
		c.members = append(c.members, t)
		for _, k := range t.kids {
			if k.racked() && k.n.BaieID == t.n.BaieID {
				k.nested = true
				empiler(k, c, depth+1)
			}
		}
	}
	for _, r := range roots {
		r.walk(func(t *topoNode) {
			switch {
			case t.racked() && !(t.parent != nil && t.parent.racked() && t.parent.n.BaieID == t.n.BaieID):
				empiler(t, cols[t.col], 0)
			case t.place == placeBelow && t.parent.place == placeRack:
				cols[t.col].below = append(cols[t.col].below, t)
			case t.place == placeFree && (t.parent == nil || t.parent.place == placeUp):
				libre.below = append(libre.below, t)
			}
		})
	}
	if len(libre.below) > 0 {
		cols = append(cols, libre)
	}

	// Sizes of the columns.
	for _, c := range cols {
		if c.rack != 0 {
			profMax := 0
			c.frameH = topoFrameT + topoFrameB - topoStackGap
			for _, m := range c.members {
				profMax = max(profMax, m.depth)
				c.frameH += m.h + topoStackGap
			}
			c.frameW = 2*topoFrameX + topoNodeW + topoIndent*profMax
		}
		c.rows = map[int]int{}
		largeur := -topoGapX
		for _, b := range c.below {
			b.row = 0
			b.measure()
			largeur += b.w + topoGapX
			b.walk(func(t *topoNode) {
				if t.place == b.place && !(t.parent != nil && t.parent.place == b.place && t.parent.stacked) {
					c.rows[t.row] = max(c.rows[t.row], t.h)
				}
			})
		}
		c.w = max(c.frameW, largeur)
	}

	// The links, by kind, and the lanes each one needs.
	type lien struct {
		p, c *topoNode
		kind int
	}
	const (
		kStem    = iota // parent above, same rack
		kRacks          // rack to another rack's device
		kDown           // upstream to a rack's device, or to the last column
		kUpRow          // upstream to upstream
		kOut            // rack to the tree below it
		kBack           // below a rack to another rack's device
		kTree           // inside a tree below a rack or in the last column
	)
	premier := func(t *topoNode) bool { return t.place == placeRack && cols[t.col].members[0] == t }
	var liens []lien
	for _, t := range all {
		p := t.parent
		if p == nil {
			continue
		}
		var k int
		switch {
		case t.nested:
			k = kStem
		case p.place == placeRack && t.place == placeRack:
			k = kRacks
		case p.place == placeRack:
			k = kOut
		case p.place == placeBelow && t.place == placeRack:
			k = kBack
		case p.place == placeUp && t.place == placeUp:
			k = kUpRow
		case p.place == placeUp:
			k = kDown
		default:
			k = kTree
		}
		liens = append(liens, lien{p, t, k})
	}
	for _, a := range amonts {
		k := kDown
		if a.amontDe.place == placeUp {
			k = kUpRow
		}
		liens = append(liens, lien{a, a.amontDe, k})
	}
	// Gutter g: right of column g (-1: left of the first).
	gouttiere := func(p, c *topoNode) (gp, gc int) {
		if c.col > p.col {
			return p.col, c.col - 1
		}
		return p.col - 1, c.col
	}
	// The lanes, counted by a first allocation in the order of the paths.
	compteG, compteH, compteB := newLanes(), newLanes(), newLanes()
	for _, x := range liens {
		switch x.kind {
		case kRacks:
			gp, gc := gouttiere(x.p, x.c)
			compteG.take(gp, x.p)
			if gp != gc {
				compteH.take(0, x.p)
				compteG.take(gc, x.p)
			}
		case kDown:
			compteH.take(0, x.p)
			if x.c.place == placeRack && !premier(x.c) {
				compteG.take(x.c.col-1, x.p)
			}
		case kOut:
			compteG.take(x.p.col, x.p)
			compteB.take(0, x.p)
		case kBack:
			compteB.take(0, x.p)
			compteG.take(x.c.col-1, x.p)
		}
	}
	nbG, nbHaut, nbBas := compteG.n, compteH.n[0], compteB.n[0]
	largeurG := func(g int) int {
		if n := nbG[g]; n > 0 {
			return 2*topoGutter + topoLane*(n-1)
		}
		if g < 0 || g >= len(cols)-1 {
			return 0
		}
		return topoGapX
	}
	bande := func(n int) int { return max(topoGapY, topoBand+topoLane*max(n-1, 0)+topoFrameT+6) }

	// Columns, left to right.
	x := topoMargin + largeurG(-1)
	for k, c := range cols {
		c.x = x
		x += c.w + largeurG(k)
	}
	departG := func(g int) int {
		if g < 0 {
			return topoMargin
		}
		return cols[g].x + cols[g].w
	}

	// Rows from top to bottom: upstream, racks, below the racks.
	var ups []*topoNode
	for _, t := range all {
		if t.place == placeUp {
			ups = append(ups, t)
		}
	}
	ups = append(ups, amonts...)
	hautRang := map[int]int{}
	derRang := -1
	for _, t := range ups {
		hautRang[t.upRow] = max(hautRang[t.upRow], t.h)
		derRang = max(derRang, t.upRow)
	}
	yRang := map[int]int{}
	y := topoMargin
	for r := 0; r <= derRang; r++ {
		if h, ok := hautRang[r]; ok {
			yRang[r] = y
			y += h + topoGapY
		}
	}
	basHaut := 0 // bottom of the upstream rows
	if derRang >= 0 {
		basHaut = y - topoGapY
	}
	yBaies := topoMargin
	if derRang >= 0 || nbHaut > 0 {
		yBaies = basHaut + bande(nbHaut)
	}
	hBaies := 0
	for _, c := range cols {
		hBaies = max(hBaies, c.frameH)
		var yy int
		if c.rack != 0 {
			yy = yBaies + topoFrameT
			for _, m := range c.members {
				m.x, m.y = c.x+topoFrameX+topoIndent*m.depth, yy
				yy += m.h + topoStackGap
			}
			l.Racks = append(l.Racks, RackFrame{ID: c.rack, Name: c.name, Path: racks + strconv.FormatInt(c.rack, 10),
				X: c.x, Y: yBaies, W: c.frameW, H: c.frameH})
		}
	}
	basBaies := yBaies + hBaies
	yDessous := basBaies + bande(nbBas)
	if hBaies == 0 {
		yDessous = yBaies + topoFrameT
	}
	for _, c := range cols {
		top := yDessous
		if c.rack == 0 {
			top = yBaies + topoFrameT
		}
		yRow := map[int]int{}
		yy := top
		for r := 0; ; r++ {
			h, ok := c.rows[r]
			if !ok {
				break
			}
			yRow[r] = yy
			yy += h + topoGapY
		}
		left := c.x
		for _, b := range c.below {
			b.arrange(left)
			left += b.w + topoGapX
			b.walk(func(t *topoNode) {
				if t.place != b.place {
					return
				}
				if t.parent == nil || t.parent.place != b.place || !t.parent.stacked {
					t.y = yRow[t.row]
				}
				if t.stacked {
					yy := t.bottom()
					for _, k := range t.treeKids() {
						k.y = yy + topoStackGap
						yy = k.bottom()
					}
				}
			})
		}
	}

	// Upstream rows, from the lowest: each box over the first box it leads
	// to, pushed right of its neighbour.
	for r := derRang; r >= 0; r-- {
		var rang []*topoNode
		ancre := map[*topoNode]int{}
		for _, t := range ups {
			if t.upRow != r {
				continue
			}
			rang = append(rang, t)
			if t.amontDe != nil {
				ancre[t] = t.amontDe.cx()
				continue
			}
			ancre[t] = topoMargin + topoNodeW/2
			for _, k := range t.kids {
				if k.place != placeBelow {
					ancre[t] = k.cx()
					break
				}
			}
		}
		// Several upstream ends of one root: side by side over it.
		parRacine := map[*topoNode][]*topoNode{}
		for _, t := range rang {
			if t.amontDe != nil {
				parRacine[t.amontDe] = append(parRacine[t.amontDe], t)
			}
		}
		for _, l := range parRacine {
			for k, t := range l {
				ancre[t] += (2*k - len(l) + 1) * (topoNodeW + topoGapX) / 2
			}
		}
		slices.SortStableFunc(rang, func(a, b *topoNode) int { return cmp.Compare(ancre[a], ancre[b]) })
		bord := topoMargin
		for _, t := range rang {
			t.x = max(ancre[t]-topoNodeW/2, bord)
			t.y = yRang[r] + hautRang[r] - t.h
			if t.amontDe == nil {
				t.y = yRang[r]
			}
			bord = t.x + topoNodeW + topoGapX
		}
	}

	// Paths.
	laneG, laneH, laneB := newLanes(), newLanes(), newLanes()
	xG := func(g int, src *topoNode) int { return departG(g) + topoGutter + topoLane*laneG.take(g, src) }
	yH := func(src *topoNode) int { return basHaut + topoBand + topoLane*laneH.take(0, src) }
	yB := func(src *topoNode) int { return basBaies + topoBand + topoLane*laneB.take(0, src) }
	if derRang < 0 {
		yH = func(src *topoNode) int { return yBaies - topoFrameT - 6 - topoLane*laneH.take(0, src) }
	}
	cote := func(p, c *topoNode) (xp, xc int) {
		if c.col > p.col {
			return p.x + topoNodeW, c.x
		}
		return p.x, c.x + topoNodeW
	}
	for _, e := range liens {
		p, c := e.p, e.c
		var d string
		switch e.kind {
		case kStem:
			d = fmt.Sprintf("M%d %dV%dH%d", p.x+topoStem, p.bottom(), c.mid(), c.x)
		case kRacks:
			gp, gc := gouttiere(p, c)
			xp, xc := cote(p, c)
			if gp == gc {
				d = fmt.Sprintf("M%d %dH%dV%dH%d", xp, p.mid(), xG(gp, p), c.mid(), xc)
			} else {
				a, yy := xG(gp, p), yH(p)
				d = fmt.Sprintf("M%d %dH%dV%dH%dV%dH%d", xp, p.mid(), a, yy, xG(gc, p), c.mid(), xc)
			}
		case kDown:
			yy := yH(p)
			if c.place == placeRack && !premier(c) {
				d = fmt.Sprintf("M%d %dV%dH%dV%dH%d", p.cx(), p.bottom(), yy, xG(c.col-1, p), c.mid(), c.x)
			} else if p.cx() == c.cx() {
				d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), c.y)
			} else {
				d = fmt.Sprintf("M%d %dV%dH%dV%d", p.cx(), p.bottom(), yy, c.cx(), c.y)
			}
		case kUpRow:
			if p.cx() == c.cx() {
				d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), c.y)
			} else {
				yy := yRang[p.upRow] + hautRang[p.upRow] + topoBand
				d = fmt.Sprintf("M%d %dV%dH%dV%d", p.cx(), p.bottom(), yy, c.cx(), c.y)
			}
		case kOut:
			a := xG(p.col, p)
			d = fmt.Sprintf("M%d %dH%dV%dH%dV%d", p.x+topoNodeW, p.mid(), a, yB(p), c.cx(), c.y)
		case kBack:
			yy := yB(p)
			d = fmt.Sprintf("M%d %dV%dH%dV%dH%d", p.cx(), p.y, yy, xG(c.col-1, p), c.mid(), c.x)
		case kTree:
			if p.stacked {
				d = fmt.Sprintf("M%d %dV%dH%d", p.x+topoStem, p.bottom(), c.mid(), c.x)
			} else if p.cx() == c.cx() {
				d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), c.y)
			} else {
				d = fmt.Sprintf("M%d %dV%dH%dV%d", p.cx(), p.bottom(), c.y-topoGapY+topoBand, c.cx(), c.y)
			}
		}
		l.Edges = append(l.Edges, d)
	}

	for _, t := range append(all, amonts...) {
		l.Nodes = append(l.Nodes, PlacedNode{NoeudTopo: t.n, X: t.x, Y: t.y, H: t.h, Upstream: t.amontDe != nil})
		l.Width = max(l.Width, t.x+topoNodeW+topoMargin)
		l.Height = max(l.Height, t.bottom()+topoMargin)
	}
	for _, c := range l.Racks {
		l.Height = max(l.Height, c.Y+c.H+topoMargin)
	}
	l.Width = max(l.Width, x+topoMargin)
	return l
}
