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
// The racks form a tree, by who feeds whom: a rack hangs under the rack
// of the nearest racked ancestor of its device closest to the root. They
// stand in levels, one row per level, the frames of a row starting on the
// same line, the racks a rack feeds side by side on the next row, centred
// under it. Inside a frame the devices of the rack stack from upstream to
// downstream, a device linked to the one above it in the same rack
// indented under it along a stem. The rest finds its place around them:
//   - upstream, above the first row: the root's named ends and the devices
//     outside any rack that lead to a rack;
//   - below a rack, before the next row: the devices outside any rack
//     plugged, through others outside any rack, into a device of that rack;
//   - in a last column, from the top of the first row: the devices linked
//     to no rack at all;
//   - beside an upstream box with upstream rows under it, on its row: the
//     devices linked to no rack plugged, through others linked to no rack,
//     into that box.
//
// The links only go down: from a rack to a rack it feeds, through the
// gutter on the right of the first, the band under its row, then the top
// of the device or the gutter on the left of the second. A link from a
// rack to a rack it does not feed would go back up or over a row: the
// device shows it as "also linked to" instead. Each link has its own lane
// in a gutter or a band, so that two links never merge. Below a rack and
// in the last column the devices form trees, children centred under their
// parent, sibling leaves stacked along a stem.
//
// The box heights are computed here, from the lines a node shows: the
// style sheet gives each line topoLineH and never wraps (relais.css,
// .topo-plan).
const (
	topoNodeW    = 196 // box width, as .noeud
	topoGapX     = 48  // between sibling subtrees, between columns
	topoGapY     = 64  // between two rows
	topoIndent   = 28  // a child stacked under its parent, from its left edge
	topoStem     = 14  // the parent's stem, from its left edge
	topoStackGap = 10  // between two stacked boxes
	topoMargin   = 16
	topoLineH    = 18
	topoBoxPad   = 15 // padding 6 + 7, borders 1 + 1
	topoLinkPad  = 8  // separator under the link lines: margin, padding, border
	topoBand     = 20 // first lane of a band, from the row above it
	topoLane     = 10 // between two lanes
	topoGutter   = 20 // first lane of a gutter, from the column on its left
	// Rack frames: around the boxes, the label in the top padding.
	topoFrameX, topoFrameT, topoFrameB = 10, 22, 8
)

// TopologyLayout is the plan of a site's topology.
type TopologyLayout struct {
	Width, Height int
	Nodes         []PlacedNode
	// Edges: one per tree link and per upstream end.
	Edges []PlacedEdge
	Racks []RackFrame
}

// PlacedEdge is a link of the plan: D its SVG path, From and To the
// indexes in Nodes of its two ends, Port the one whose box shows its ports.
type PlacedEdge struct {
	D              string
	From, To, Port int
}

// PlacedNode is a node of a tree at its place: X, Y, its top left corner,
// H its height. N: its index in Nodes, as the links name it. Upstream: an
// upstream end of the root, shown above it.
type PlacedNode struct {
	NoeudTopo
	N        int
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
	placeSide         // beside its upstream box, on its row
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
	// dist: its distance from the root; left: that of its subtree below a
	// rack or in the last column; aussi: its link drawn as "also linked
	// to", not as a line.
	dist, left int
	aussi      bool
	x, y, h    int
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
			k.x, k.left = left+topoIndent, left+topoIndent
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
	t.left = left
}

// walk calls f on the tree, parents first.
func (t *topoNode) walk(f func(*topoNode)) {
	f(t)
	for _, k := range t.kids {
		k.walk(f)
	}
}

// column is a rack (rack != 0) with the trees below it, or the last
// column.
type column struct {
	rack    int64
	name    string
	members []*topoNode // stack order
	below   []*topoNode // roots of the trees under the rack, or of the last column
	frameW  int
	frameH  int
	x, w    int
	rows    map[int]int // row heights of its trees
	// The rack tree: its device closest to the root, the rack that feeds
	// it, the racks it feeds, its level; its gutters' widths, the width of
	// its subtree of racks.
	head   *topoNode
	feeder *column
	fed    []*column
	level  int
	gl, gr int
	span   int
}

// footprint is the width of a rack with its gutters.
func (c *column) footprint() int { return c.gl + c.w + c.gr }

// measure sets the span of the subtree of racks.
func (c *column) measure() {
	c.span = -topoGapX
	for _, k := range c.fed {
		k.measure()
		c.span += k.span + topoGapX
	}
	c.span = max(c.span, c.footprint())
}

// arrange sets the x of the subtree of racks that starts at left: the
// racks it feeds side by side, it centred over them.
func (c *column) arrange(left int) {
	span := -topoGapX
	for _, k := range c.fed {
		span += k.span + topoGapX
	}
	x := left + (c.span-span)/2
	for _, k := range c.fed {
		k.arrange(x)
		x += k.span + topoGapX
	}
	c.x = left + (c.span-c.footprint())/2 + c.gl
}

// gutterWidth is the width of a gutter of n lanes, from its box.
func gutterWidth(n int) int {
	if n == 0 {
		return 0
	}
	// The last lane keeps topoGutter clear of what stands past the gutter.
	return 2*topoGutter + topoLane*(n-1)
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
		t.dist = prof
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
	// The last upstream row: the boxes right over the racks.
	dernier := -1
	for _, t := range all {
		if t.place == placeUp {
			dernier = max(dernier, t.upRow)
		}
	}
	// A tree linked to no rack, plugged into an upstream box with upstream
	// rows under it, stands beside that box: down in the last column, its
	// link would run along the trunk of the rows below, from another box.
	var cotes []*column // by box, in the order of the walk
	coteDe := map[*topoNode]*column{}
	for _, t := range all {
		if p := t.parent; t.place == placeFree && p != nil && p.place == placeUp && p.upRow < dernier {
			t.walk(func(k *topoNode) { k.place = placeSide })
			if coteDe[p] == nil {
				coteDe[p] = &column{}
				cotes = append(cotes, coteDe[p])
			}
			coteDe[p].below = append(coteDe[p].below, t)
		}
	}

	// The rack tree. source is the rack a link from t comes from: its own,
	// or that of its nearest racked ancestor; nil upstream or in the last
	// column.
	source := func(t *topoNode) *column {
		if t.place == placeRack || t.place == placeBelow {
			return cols[t.col]
		}
		return nil
	}
	for _, t := range all {
		if t.racked() {
			if c := cols[t.col]; c.head == nil || t.dist < c.head.dist {
				c.head = t
			}
		}
	}
	var racines []*column // racks fed by none, in the order of the walk
	for _, c := range cols {
		if c.head.parent != nil {
			c.feeder = source(c.head.parent)
		}
		if c.feeder != nil {
			c.feeder.fed = append(c.feeder.fed, c)
		} else {
			racines = append(racines, c)
		}
	}
	var niveler func(c *column, n int)
	niveler = func(c *column, n int) {
		c.level = n
		for _, k := range c.fed {
			niveler(k, n+1)
		}
	}
	for _, c := range racines {
		niveler(c, 0)
	}
	// A link into a rack from another rack than its feeder: "also linked
	// to" on the device, on a copy of its node.
	for _, t := range all {
		p := t.parent
		if p == nil || !t.racked() || t.n.BaieID == p.n.BaieID && p.racked() || source(p) == cols[t.col].feeder {
			continue
		}
		l := t.n.Lien
		l.Vers, l.VersID = p.n.Nom, p.n.ID
		t.n.Aussi = append(slices.Clone(t.n.Aussi), l)
		t.n.Lien = LienTopo{}
		t.aussi, t.h = true, topoHeight(t.n)
	}

	// Stacks: each rack's devices from upstream to downstream, a child of
	// the same rack right under its parent.
	libre := &column{}
	for _, t := range all {
		if t.place == placeFree {
			t.col = len(cols)
		}
	}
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

	// Sizes of the columns; their trees laid out from x 0.
	for _, c := range append(append(cols, libre), cotes...) {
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
			b.arrange(largeur + topoGapX)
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
		kStem  = iota // parent above, same rack
		kRacks        // rack to a rack it feeds
		kDown         // upstream to a rack's device, or to the last column
		kUpRow        // upstream to upstream
		kOut          // rack to the tree below it
		kBack         // below a rack to a rack it feeds
		kTree         // inside a tree below a rack, in the last column or beside an upstream box
		kSide         // upstream to the tree beside it
	)
	premier := func(t *topoNode) bool { return t.place == placeRack && cols[t.col].members[0] == t }
	var liens []lien
	for _, t := range all {
		p := t.parent
		if p == nil || t.aussi {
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
		case p.place == placeUp && t.place == placeSide:
			k = kSide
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
	// A tree below a rack leaves for a rack it feeds through the gap on the
	// right of its subtree, or through the rack's right gutter when that
	// subtree ends the rack's trees.
	parDroite := func(p *topoNode) bool { return p.left+p.w+topoGutter >= cols[p.col].x+cols[p.col].w }
	// The lanes, counted by a first allocation: gutters right and left of
	// each rack, the band over the first row (slot 0), under the frames
	// and between the rows (slot: the row's level).
	compteD, compteG, compteH, compteB, compteI := newLanes(), newLanes(), newLanes(), newLanes(), newLanes()
	for _, x := range liens {
		switch x.kind {
		case kRacks, kBack:
			if x.kind == kRacks || parDroite(x.p) {
				compteD.take(x.p.col, x.p)
			}
			compteI.take(cols[x.p.col].level, x.p)
			if !premier(x.c) {
				compteG.take(x.c.col, x.p)
			}
		case kDown:
			compteH.take(0, x.p)
			if x.c.place == placeRack && !premier(x.c) {
				compteG.take(x.c.col, x.p)
			}
		case kOut:
			compteD.take(x.p.col, x.p)
			compteB.take(cols[x.p.col].level, x.p)
		}
	}
	nbHaut := compteH.n[0]
	// An upstream box with upstream rows below it leaves for a rack by its
	// left side, down a lane left of those rows: never behind the boxes
	// under it. Room for these lanes is kept on the left.
	parCote := func(x lien) bool { return x.kind == kDown && x.p.amontDe == nil && x.p.upRow < dernier }
	compteC := newLanes()
	for _, x := range liens {
		if parCote(x) {
			compteC.take(0, x.p)
		}
	}
	bande := func(n int) int { return max(topoGapY, topoBand+topoLane*max(n-1, 0)+topoFrameT+6) }

	// Racks, left to right: each tree of racks after the previous one,
	// then the last column.
	for k, c := range cols {
		c.gl, c.gr = gutterWidth(compteG.n[k]), gutterWidth(compteD.n[k])
	}
	x := topoMargin + gutterWidth(compteC.n[0])
	for _, c := range racines {
		c.measure()
		c.arrange(x)
		x += c.span + topoGapX
	}
	if len(cols) == 0 {
		x += topoGapX
	}
	libre.x = x - topoGapX
	for _, c := range append(cols, libre) {
		for _, b := range c.below {
			b.walk(func(t *topoNode) {
				if t.place == b.place {
					t.x += c.x
					t.left += c.x
				}
			})
		}
	}

	// poser places the trees of a column from top; it returns their bottom.
	poser := func(c *column, top int) int {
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
		bas := top
		for _, b := range c.below {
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
				bas = max(bas, t.bottom())
			})
		}
		return bas
	}

	// Rows from top to bottom: upstream, then each level of racks with
	// the trees below them.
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
	// A row holds the trees beside its boxes, from half their height down.
	for p, c := range coteDe {
		hautRang[p.upRow] = max(hautRang[p.upRow], p.h/2+topoBand+poser(c, 0))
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
	basCadres, basNiveau := map[int]int{}, map[int]int{} // by level
	y = yBaies
	for n := 0; ; n++ {
		var rang []*column
		for _, c := range cols {
			if c.level == n {
				rang = append(rang, c)
			}
		}
		if len(rang) == 0 {
			break
		}
		hCadres := 0
		for _, c := range rang {
			hCadres = max(hCadres, c.frameH)
			yy := y + topoFrameT
			for _, m := range c.members {
				m.x, m.y = c.x+topoFrameX+topoIndent*m.depth, yy
				yy += m.h + topoStackGap
			}
			l.Racks = append(l.Racks, RackFrame{ID: c.rack, Name: c.name, Path: racks + strconv.FormatInt(c.rack, 10),
				X: c.x, Y: y, W: c.frameW, H: c.frameH})
		}
		basCadres[n] = y + hCadres
		bas := basCadres[n]
		for _, c := range rang {
			if len(c.below) > 0 {
				bas = max(bas, poser(c, basCadres[n]+bande(compteB.n[n])))
			}
		}
		basNiveau[n] = bas
		y = bas + bande(compteI.n[n])
	}
	poser(libre, yBaies+topoFrameT)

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
				if k.place != placeBelow && k.place != placeSide {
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
			// Its trees on its right, their tops below its middle.
			if c := coteDe[t]; c != nil {
				c.x = bord
				for _, b := range c.below {
					b.walk(func(k *topoNode) {
						k.x += c.x
						k.left += c.x
					})
				}
				poser(c, t.mid()+topoBand)
				bord = c.x + c.w + topoGapX
			}
		}
	}

	// Paths. The nodes go out in this order: a link names its ends by index.
	rangDe := map[*topoNode]int{}
	for i, t := range append(all, amonts...) {
		rangDe[t] = i
	}
	laneD, laneG, laneH, laneB, laneI, laneT, laneC := newLanes(), newLanes(), newLanes(), newLanes(), newLanes(), newLanes(), newLanes()
	xD := func(c int, src *topoNode) int {
		return cols[c].x + cols[c].w + topoGutter + topoLane*laneD.take(c, src)
	}
	xG := func(c int, src *topoNode) int { return cols[c].x - topoGutter - topoLane*laneG.take(c, src) }
	yH := func(src *topoNode) int { return basHaut + topoBand + topoLane*laneH.take(0, src) }
	yB := func(n int, src *topoNode) int { return basCadres[n] + topoBand + topoLane*laneB.take(n, src) }
	yI := func(n int, src *topoNode) int { return basNiveau[n] + topoBand + topoLane*laneI.take(n, src) }
	if derRang < 0 {
		yH = func(src *topoNode) int { return yBaies - topoFrameT - 6 - topoLane*laneH.take(0, src) }
	}
	// entrer: from a band above c, into c: through its top, or through its
	// rack's left gutter when it is not the first of the rack.
	entrer := func(p, c *topoNode) string {
		if c.place == placeRack && !premier(c) {
			return fmt.Sprintf("H%dV%dH%d", xG(c.col, p), c.mid(), c.x)
		}
		return fmt.Sprintf("H%dV%d", c.cx(), c.y)
	}
	for _, e := range liens {
		p, c := e.p, e.c
		var d string
		switch e.kind {
		case kStem:
			d = fmt.Sprintf("M%d %dV%dH%d", p.x+topoStem, p.bottom(), c.mid(), c.x)
		case kRacks, kBack:
			var a int
			if e.kind == kRacks || parDroite(p) {
				a = xD(p.col, p)
			} else {
				a = p.left + p.w + topoGutter + topoLane*laneT.take(p.left+p.w, p)
			}
			d = fmt.Sprintf("M%d %dH%dV%d", p.x+topoNodeW, p.mid(), a, yI(cols[p.col].level, p)) + entrer(p, c)
		case kDown:
			if parCote(e) {
				// Left of every upstream box from its row down.
				g := p.x
				for _, t := range all {
					if t.place == placeUp && t.upRow >= p.upRow {
						g = min(g, t.x)
					}
				}
				g = max(g-topoGutter-topoLane*laneC.take(0, p), topoLane/2)
				d = fmt.Sprintf("M%d %dH%dV%d", p.x, p.mid(), g, yH(p)) + entrer(p, c)
				break
			}
			d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), yH(p)) + entrer(p, c)
		case kUpRow:
			if p.cx() == c.cx() {
				d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), c.y)
			} else {
				yy := yRang[p.upRow] + hautRang[p.upRow] + topoBand
				d = fmt.Sprintf("M%d %dV%dH%dV%d", p.cx(), p.bottom(), yy, c.cx(), c.y)
			}
		case kOut:
			d = fmt.Sprintf("M%d %dH%dV%dH%dV%d", p.x+topoNodeW, p.mid(), xD(p.col, p), yB(cols[p.col].level, p), c.cx(), c.y)
		case kSide:
			d = fmt.Sprintf("M%d %dH%dV%d", p.x+topoNodeW, p.mid(), c.cx(), c.y)
		case kTree:
			if p.stacked {
				d = fmt.Sprintf("M%d %dV%dH%d", p.x+topoStem, p.bottom(), c.mid(), c.x)
			} else if p.cx() == c.cx() {
				d = fmt.Sprintf("M%d %dV%d", p.cx(), p.bottom(), c.y)
			} else {
				d = fmt.Sprintf("M%d %dV%dH%dV%d", p.cx(), p.bottom(), c.y-topoGapY+topoBand, c.cx(), c.y)
			}
		}
		port := c
		if p.amontDe != nil {
			port = p
		}
		l.Edges = append(l.Edges, PlacedEdge{D: d, From: rangDe[p], To: rangDe[c], Port: rangDe[port]})
	}

	for _, t := range append(all, amonts...) {
		l.Nodes = append(l.Nodes, PlacedNode{NoeudTopo: t.n, N: len(l.Nodes), X: t.x, Y: t.y, H: t.h, Upstream: t.amontDe != nil})
		l.Width = max(l.Width, t.x+topoNodeW+topoMargin)
		l.Height = max(l.Height, t.bottom()+topoMargin)
	}
	for _, c := range l.Racks {
		l.Height = max(l.Height, c.Y+c.H+topoMargin)
	}
	for _, c := range cols {
		l.Width = max(l.Width, c.x+c.w+c.gr+topoMargin)
	}
	return l
}
