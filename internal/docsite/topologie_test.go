package docsite

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// plan is a test site for the topology: its devices and their ports,
// linked on both sides as ecrirePorts saves them.
type plan struct {
	equipements []Equipement
	ports       map[int64][]Port
}

// eq adds device id, of this type, with n ports.
func (p *plan) eq(id int64, nom, typ string, n int) {
	if p.ports == nil {
		p.ports = map[int64][]Port{}
	}
	p.equipements = append(p.equipements, Equipement{ID: id, Nom: nom, Type: typ, Ports: n})
	l := make([]Port, n)
	for k := range l {
		l[k].Numero = k + 1
	}
	p.ports[id] = l
}

// relier plugs side fa of port pa of a into side fb of port pb of b.
func (p *plan) relier(a int64, pa int, fa string, b int64, pb int, fb string) {
	*p.ports[a][pa-1].lien(fa) = Lien{ID: b, Port: pb, Face: fb}
	*p.ports[b][pb-1].lien(fb) = Lien{ID: a, Port: pa, Face: fa}
}

// texte sets free text on the front side of port n of a.
func (p *plan) texte(a int64, n int, texte string) { p.ports[a][n-1].Avant = Lien{Texte: texte} }

func (p *plan) topologie() Topologie { return ConstruireTopologie(p.equipements, p.ports) }

// dessin returns a tree as indented lines: "name [top↔bottom]", the
// clients, the secondary links; the root's upstream first.
func dessin(n NoeudTopo) string {
	var b strings.Builder
	var ecrire func(n NoeudTopo, prof int)
	ecrire = func(n NoeudTopo, prof int) {
		b.WriteString(strings.Repeat("  ", prof))
		if n.Texte != "" {
			b.WriteString("« " + n.Texte + " »")
		} else {
			b.WriteString(n.Nom)
		}
		if prof > 0 || n.Lien.Bas != 0 || n.Lien.Haut != 0 {
			b.WriteString(" [" + n.Lien.Ports() + "]")
		}
		if len(n.Lien.Via) > 0 {
			b.WriteString(" via " + strings.Join(n.Lien.Via, ","))
		}
		if n.Lien.Support != "" {
			b.WriteString(" " + n.Lien.Support)
		}
		if n.Clients > 0 {
			b.WriteString(" +" + strings.Repeat("c", n.Clients))
		}
		for _, a := range n.Aussi {
			b.WriteString(" aussi " + a.Vers + " [" + a.Ports() + "]")
		}
		b.WriteString("\n")
		for _, e := range n.Enfants {
			ecrire(e, prof+1)
		}
	}
	for _, a := range n.Amont {
		b.WriteString("^ « " + a.Texte + " » [" + a.Lien.Ports() + "]\n")
	}
	ecrire(n, 0)
	return b.String()
}

func verifierDessin(t *testing.T, quoi string, n NoeudTopo, veut string) {
	t.Helper()
	if got := dessin(n); got != veut {
		t.Errorf("%s :\n%s\nattendu :\n%s", quoi, got, veut)
	}
}

// TestTopologieChaine: firewall → switch → access point; the firewall is
// the root, even if it is not the most linked.
func TestTopologieChaine(t *testing.T) {
	var p plan
	p.eq(1, "AP-01", "borne", 1)
	p.eq(2, "FW-01", "pare-feu", 4)
	p.eq(3, "SW-01", "switch", 24)
	p.eq(4, "AP-02", "borne", 1)
	p.relier(2, 2, FaceAvant, 3, 24, FaceAvant)
	p.relier(3, 1, FaceAvant, 1, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 4, 1, FaceAvant)
	p.ports[3][23].Connecteur = "sfp"
	x := p.topologie()
	if x.Vide() || len(x.Arbres) != 1 || len(x.SansLien) != 0 {
		t.Fatalf("%+v", x)
	}
	verifierDessin(t, "chaîne", x.Arbres[0], "FW-01\n  SW-01 [2 ↔ 24]\n    AP-01 [1 ↔ 1]\n    AP-02 [2 ↔ 1]\n")
	if c := x.Arbres[0].Enfants[0].Lien.Connecteur; c != "sfp" {
		t.Errorf("connecteur %q", c)
	}
	if !x.Arbres[0].Enfants[0].Pile() || x.Arbres[0].Pile() {
		t.Error("pile : deux feuilles s'empilent, un seul enfant non")
	}
}

// TestTopologieRacineSansPareFeu: without firewall or router, the root is
// the most linked infrastructure device.
func TestTopologieRacineSansPareFeu(t *testing.T) {
	var p plan
	p.eq(1, "AP-01", "borne", 1)
	p.eq(2, "AP-02", "borne", 1)
	p.eq(3, "SW-CORE", "switch", 8)
	p.eq(4, "SW-A", "switch", 8)
	p.relier(4, 8, FaceAvant, 3, 1, FaceAvant)
	p.relier(4, 1, FaceAvant, 1, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 2, 1, FaceAvant)
	p.ports[3][2].Avant = Lien{ID: 9, Port: 1, Face: FaceAvant} // device absent: ignored
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	// SW-A and SW-CORE have two links each: on a tie, the name.
	verifierDessin(t, "sans pare-feu", x.Arbres[0], "SW-A\n  AP-01 [1 ↔ 1]\n  SW-CORE [8 ↔ 1]\n    AP-02 [2 ↔ 1]\n")
}

// TestTopologiePanneau: switch → panel (front) → panel (back) → panel in
// another room → switch: a single link, between the switches, with the
// panels crossed and the medium.
func TestTopologiePanneau(t *testing.T) {
	var p plan
	p.eq(1, "SW-AGG", "switch", 24)
	p.eq(2, "PP-FO-A", "panneau", 12)
	p.eq(3, "PP-FO-B", "panneau", 12)
	p.eq(4, "SW-B", "switch", 24)
	p.relier(1, 24, FaceAvant, 2, 3, FaceAvant)
	p.relier(2, 3, FaceArriere, 3, 5, FaceArriere)
	p.relier(3, 5, FaceAvant, 4, 1, FaceAvant)
	p.ports[2][2].Support = "fibre-duplex"
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	for _, n := range []NoeudTopo{x.Arbres[0], x.Arbres[0].Enfants[0]} {
		if n.Type == "panneau" {
			t.Error("un panneau est devenu un nœud")
		}
	}
	verifierDessin(t, "panneau", x.Arbres[0], "SW-AGG\n  SW-B [24 ↔ 1] via PP-FO-A,PP-FO-B fibre-duplex\n")
	// Seen from the other side, the same link: the panels in reverse order.
	p.eq(5, "FW", "pare-feu", 2)
	p.relier(5, 1, FaceAvant, 4, 24, FaceAvant)
	verifierDessin(t, "panneau, racine en face", p.topologie().Arbres[0],
		"FW\n  SW-B [1 ↔ 24]\n    SW-AGG [1 ↔ 24] via PP-FO-B,PP-FO-A fibre-duplex\n")
}

// TestTopologieCycle: a ring of switches does not loop; the link that
// closes the ring is secondary, shown once.
func TestTopologieCycle(t *testing.T) {
	var p plan
	p.eq(1, "FW", "pare-feu", 2)
	p.eq(2, "SW-1", "switch", 8)
	p.eq(3, "SW-2", "switch", 8)
	p.eq(4, "SW-3", "switch", 8)
	p.relier(1, 1, FaceAvant, 2, 1, FaceAvant)
	p.relier(2, 2, FaceAvant, 3, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 4, 1, FaceAvant)
	p.relier(4, 2, FaceAvant, 2, 3, FaceAvant)
	x := p.topologie()
	verifierDessin(t, "cycle", x.Arbres[0], "FW\n  SW-1 [1 ↔ 1]\n    SW-2 [2 ↔ 1]\n    SW-3 [3 ↔ 2] aussi SW-2 [2 ↔ 1]\n")
	if n := compterNoeuds(x.Arbres[0]); n != 4 {
		t.Errorf("%d nœuds", n)
	}
}

// TestTopologieDoubleLiaison: two cables between the same switches: one
// link in the tree, the other secondary.
func TestTopologieDoubleLiaison(t *testing.T) {
	var p plan
	p.eq(1, "SW-AGG", "switch", 24)
	p.eq(2, "SW-B", "switch", 24)
	p.relier(1, 23, FaceAvant, 2, 23, FaceAvant)
	p.relier(1, 24, FaceAvant, 2, 24, FaceAvant)
	x := p.topologie()
	verifierDessin(t, "double", x.Arbres[0], "SW-AGG\n  SW-B [23 ↔ 23] aussi SW-AGG [24 ↔ 24]\n")
}

// TestTopologieIsoleEtClients: clients are not nodes, counted once on
// the device that carries them, panel crossed; an infrastructure device
// without any link is apart; a lone client does not make a tree.
func TestTopologieIsoleEtClients(t *testing.T) {
	var p plan
	p.eq(1, "SW-01", "switch", 24)
	p.eq(2, "CAM-01", "camera", 1)
	p.eq(3, "CAM-02", "camera", 1)
	p.eq(4, "NVR", "enregistreur", 4)
	p.eq(5, "PP", "panneau", 24)
	p.eq(6, "AP-SEUL", "borne", 1)
	p.eq(7, "CAM-03", "camera", 1)
	p.eq(8, "SRV", "serveur", 2)
	p.relier(1, 1, FaceAvant, 2, 1, FaceAvant)
	p.relier(1, 2, FaceAvant, 5, 2, FaceAvant)
	p.relier(5, 2, FaceArriere, 3, 1, FaceAvant)
	p.relier(1, 3, FaceAvant, 4, 1, FaceAvant)
	p.relier(1, 4, FaceAvant, 4, 2, FaceAvant) // same client, two cables
	p.relier(4, 3, FaceAvant, 7, 1, FaceAvant) // behind a client: nothing
	p.relier(8, 1, FaceAvant, 7, 1, FaceAvant)
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	verifierDessin(t, "clients", x.Arbres[0], "SW-01 +ccc\n")
	if len(x.SansLien) != 1 || x.SansLien[0].Nom != "AP-SEUL" {
		t.Errorf("sans lien : %+v", x.SansLien)
	}
}

// TestTopologieTexteLibre: free text on an infrastructure device is a
// named end; on the root, it is upstream; behind a panel too; on a
// client, nothing.
func TestTopologieTexteLibre(t *testing.T) {
	var p plan
	p.eq(1, "FW", "pare-feu", 4)
	p.eq(2, "SW", "switch", 24)
	p.eq(3, "PP", "panneau", 4)
	p.eq(4, "CAM", "camera", 1)
	p.texte(1, 1, "Arrivée opérateur")
	p.relier(1, 2, FaceAvant, 2, 1, FaceAvant)
	p.relier(2, 24, FaceAvant, 3, 1, FaceAvant)
	p.ports[3][0].Arriere = Lien{Texte: "Fibre colonne B"}
	p.relier(2, 23, FaceAvant, 3, 2, FaceAvant) // empty back: nothing
	p.texte(4, 1, "Prise murale 12")
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	verifierDessin(t, "texte", x.Arbres[0], "^ « Arrivée opérateur » [1]\nFW\n  SW [2 ↔ 1]\n    « Fibre colonne B » [24] via PP\n")
	// On its own, free text is enough to make a tree.
	var q plan
	q.eq(1, "SW", "switch", 2)
	q.texte(1, 1, "Fibre colonne B")
	if y := q.topologie(); len(y.Arbres) != 1 || len(y.SansLien) != 0 {
		t.Errorf("texte seul : %+v", y)
	}
}

// TestTopologieVide: without devices, or without links, nothing to draw;
// the trees of several islands, firewall root first.
func TestTopologieVide(t *testing.T) {
	if x := ConstruireTopologie(nil, nil); !x.Vide() || len(x.SansLien) != 0 {
		t.Errorf("site vide : %+v", x)
	}
	var p plan
	p.eq(1, "SW", "switch", 2)
	p.eq(2, "CAM", "camera", 1)
	p.eq(3, "SRV", "serveur", 1)
	p.relier(2, 1, FaceAvant, 3, 1, FaceAvant)
	if x := p.topologie(); !x.Vide() {
		t.Errorf("sans lien d'infrastructure : %+v", x)
	}
	p.eq(4, "SW-B", "switch", 2)
	p.eq(5, "SW-C", "switch", 2)
	p.eq(6, "RT", "routeur", 2)
	p.eq(7, "SW-D", "switch", 2)
	p.relier(4, 1, FaceAvant, 5, 1, FaceAvant)
	p.relier(6, 1, FaceAvant, 7, 1, FaceAvant)
	x := p.topologie()
	var racines []string
	for _, a := range x.Arbres {
		racines = append(racines, a.Nom)
	}
	if !slices.Equal(racines, []string{"RT", "SW-B"}) {
		t.Errorf("racines %v", racines)
	}
}

func compterNoeuds(n NoeudTopo) int {
	k := 1
	for _, e := range n.Enfants {
		k += compterNoeuds(e)
	}
	return k
}

// TestPageTopologie: the tab is on the site's pages and the page is read
// with the same rights as the devices; empty without links; then the
// tree, clickable nodes, clients counted without being shown, and the
// devices without links apart.
func TestPageTopologie(t *testing.T) {
	d, envoyer := hub(t)
	for _, f := range []url.Values{
		{"nom": {"FW-01"}, "type": {"pare-feu"}, "ports": {"4"}, "adresse": {"192.0.2.1"}},
		{"nom": {"SW-01"}, "type": {"switch"}, "ports": {"24"}},
		{"nom": {"CAM-01"}, "type": {"camera"}, "ports": {"1"}},
		{"nom": {"AP-01"}, "type": {"borne"}, "ports": {"1"}},
		{"nom": {"AP-SEULE"}, "type": {"borne"}, "ports": {"1"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	vide := envoyer("GET", "/sites/1/topology", nil, "zoe")
	if vide.Code != http.StatusOK {
		t.Fatalf("lecture : %d", vide.Code)
	}
	contient(t, "vide", vide.Body.String(), `class="on" href="/sites/1/topology" aria-current="page">Topologie</a>`, `<div class="empty">Aucun lien documenté</div>`)
	exclut(t, "vide", vide.Body.String(), "AP-SEULE")
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"na_24": {"FW-01"}, "pa_24": {"2"}, "na_1": {"CAM-01"}, "na_2": {"AP-01"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	// By default, the infrastructure only: no access point, no client.
	corps := envoyer("GET", "/sites/1/topology", nil, "zoe").Body.String()
	contient(t, "infra", corps, `href="/sites/1/equipment/1"`, `href="/sites/1/equipment/2"`, "192.0.2.1", `<span class="mono">2 ↔ 24</span>`,
		`<a class="chip" href="/sites/1/topology?clients=1" aria-pressed="false">Clients</a>`)
	exclut(t, "infra", corps, `href="/sites/1/equipment/4"`, `href="/sites/1/equipment/5"`, "1 client", "Sans lien", "CAM-01")
	// The switch shows them as before.
	tout := envoyer("GET", "/sites/1/topology?clients=1", nil, "zoe").Body.String()
	contient(t, "clients", tout, `href="/sites/1/equipment/1"`, `href="/sites/1/equipment/2"`, `href="/sites/1/equipment/4"`, "192.0.2.1",
		`<span class="mono">2 ↔ 24</span>`, "1 client", "Sans lien", `href="/sites/1/equipment/5"`,
		`<a class="chip" href="/sites/1/topology" aria-pressed="true">Clients</a>`)
	exclut(t, "clients", tout, "CAM-01", `href="/sites/1/equipment/3"`, `<p class="muted">`)
	// One plan: each device once, the links as paths, no island separator.
	contient(t, "plan", corps, `<div class="topo-plan" style="width:`, `<svg class="topo-fils"`, `<path d="M`)
	if n := strings.Count(corps, `href="/sites/1/equipment/2"`); n != 1 {
		t.Errorf("SW-01 dessiné %d fois", n)
	}
	exclut(t, "plan", corps, `class="ilot"`, "topo-baie", "ZgotmplZ")
	// A rack: a dashed frame that leads to it.
	if w := envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"Baie A"}, "hauteur": {"42"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE site_equipements SET baie_id = (SELECT id FROM site_baies WHERE nom = 'Baie A'), position_u = 1, hauteur_u = 1 WHERE nom = 'FW-01'`); err != nil {
		t.Fatal(err)
	}
	contient(t, "baie", envoyer("GET", "/sites/1/topology", nil, "zoe").Body.String(), `<a class="topo-baie" href="/sites/1/racks/`, `<span>Baie A</span>`)
	// The tab on the site's other pages.
	contient(t, "équipements", envoyer("GET", "/sites/1/equipment", nil, "zoe").Body.String(), `href="/sites/1/topology"`)
	// Invisible or unknown site: 404.
	for _, c := range []string{"/sites/2/topology", "/sites/9/topology"} {
		if w := envoyer("GET", c, nil, "marc"); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", c, w.Code)
		}
	}
}

// TestTopologyTextNamesADevice: free text that names a device of the site,
// alone or followed by one of its ports ("sw-core-01 1", typed before
// that device's sheet existed), is that device: one tree, each device
// once, instead of one island per link with "ghost" ends.
func TestTopologyTextNamesADevice(t *testing.T) {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-core-01", "switch", 8)
	p.eq(3, "sw-access-01", "switch", 8)
	p.eq(4, "ap-01", "borne", 1)
	p.eq(5, "ap-02", "borne", 1)
	p.texte(1, 1, "SW-CORE-01 1")
	p.texte(2, 2, "sw-access-01 8")
	p.relier(4, 1, FaceAvant, 3, 1, FaceAvant)
	p.texte(5, 1, "sw-access-01") // no port: the access switch's port 2 says ap-02
	p.ports[3][1].Avant = Lien{ID: 5, Port: 1, Face: FaceAvant}
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	verifierDessin(t, "texte nommant un équipement", x.Arbres[0],
		"fw-01\n  sw-core-01 [1 ↔ 1]\n    sw-access-01 [2 ↔ 8]\n      ap-01 [1 ↔ 1]\n      ap-02 [2 ↔ 1]\n")
	// Text that names no device, or a port the device does not have,
	// stays a named end.
	var q plan
	q.eq(1, "fw-01", "pare-feu", 4)
	q.eq(2, "sw-core-01", "switch", 8)
	q.texte(1, 1, "sw-core-01 9")
	q.texte(1, 2, "Arrivée opérateur")
	verifierDessin(t, "texte libre", q.topologie().Arbres[0], "^ « sw-core-01 9 » [1]\n^ « Arrivée opérateur » [2]\nfw-01\n")
}

// baie puts device id into rack baieID, named nom.
func (p *plan) baie(id, baieID int64, nom string) {
	for k := range p.equipements {
		if p.equipements[k].ID == id {
			p.equipements[k].BaieID, p.equipements[k].Baie = baieID, nom
		}
	}
}

type rect struct{ x, y, w, h int }

func (a rect) chevauche(b rect) bool {
	return a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h
}

func (a rect) contient(b rect) bool {
	return a.x <= b.x && a.y <= b.y && b.x+b.w <= a.x+a.w && b.y+b.h <= a.y+a.h
}

func boite(n PlacedNode) rect { return rect{n.X, n.Y, topoNodeW, n.H} }

// planSite is a small site: firewall, core and access switches in rack A,
// a second access switch in rack B behind a panel, three access points
// outside any rack, a server (a client), an operator line, and a second
// link between the two access switches.
func planSite() plan {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-core-01", "switch", 24)
	p.eq(3, "sw-access-01", "switch", 24)
	p.eq(4, "pp-b", "panneau", 24)
	p.eq(5, "sw-access-02", "switch", 24)
	p.eq(6, "ap-01", "borne", 1)
	p.eq(7, "ap-02", "borne", 1)
	p.eq(8, "ap-03", "borne", 1)
	p.eq(9, "srv-01", "serveur", 2)
	p.baie(1, 10, "Rack A")
	p.baie(2, 10, "Rack A")
	p.baie(3, 10, "Rack A")
	p.baie(4, 11, "Rack B")
	p.baie(5, 11, "Rack B")
	p.baie(9, 11, "Rack B")
	p.texte(1, 1, "Arrivée opérateur")
	p.relier(1, 2, FaceAvant, 2, 24, FaceAvant)
	p.relier(2, 1, FaceAvant, 3, 24, FaceAvant)
	p.relier(2, 2, FaceAvant, 4, 1, FaceArriere)
	p.relier(4, 1, FaceAvant, 5, 24, FaceAvant)
	p.relier(3, 1, FaceAvant, 6, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 7, 1, FaceAvant)
	p.relier(5, 1, FaceAvant, 8, 1, FaceAvant)
	p.relier(5, 2, FaceAvant, 9, 1, FaceAvant)
	p.relier(3, 23, FaceAvant, 5, 23, FaceAvant)
	return p
}

// TestTopologyLayout: one drawn node per device; rack B, fed by rack A,
// on the level under it; see verifierPlan.
func TestTopologyLayout(t *testing.T) {
	p := planSite()
	topo := p.topologie()
	if len(topo.Arbres) != 1 {
		t.Fatalf("%d arbres", len(topo.Arbres))
	}
	l := LayOutTopology(topo.Arbres, "/sites/1/racks/")
	vus := map[int64]int{}
	nommes := 0
	for _, n := range l.Nodes {
		if n.Texte != "" {
			nommes++
			continue
		}
		vus[n.ID]++
	}
	for _, id := range []int64{1, 2, 3, 5, 6, 7, 8} {
		if vus[id] != 1 {
			t.Errorf("équipement %d dessiné %d fois", id, vus[id])
		}
	}
	if len(vus) != 7 || nommes != 1 {
		t.Errorf("nœuds : %v, %d nommés", vus, nommes)
	}
	if len(l.Edges) != 7 {
		t.Errorf("%d liens tracés, 7 attendus", len(l.Edges))
	}
	for _, c := range l.Racks {
		if c.Path != "/sites/1/racks/"+map[string]string{"Rack A": "10", "Rack B": "11"}[c.Name] {
			t.Errorf("cadre %s : chemin %q", c.Name, c.Path)
		}
	}
	verifierPlan(t, topo.Arbres, l, 2)
	// Inside its frame, a rack reads from upstream to downstream.
	y := map[int64]int{}
	for _, n := range l.Nodes {
		y[n.ID] = n.Y
	}
	if !(y[1] < y[2] && y[2] < y[3]) {
		t.Errorf("Rack A dans le désordre : %v", y)
	}
	// The operator line above the racks, the access points under them.
	haut := l.Racks[0].Y
	for _, n := range l.Nodes {
		switch {
		case n.Upstream && n.Y+n.H >= haut:
			t.Errorf("%s pas au-dessus des baies", n.Texte)
		case n.Type == "borne" && n.Y <= haut:
			t.Errorf("%s pas sous les baies", n.Nom)
		}
	}
}

// TestTopologyLayoutScatteredRack: devices of one rack far apart in the
// tree, and a second island: still one frame per rack; see verifierPlan.
func TestTopologyLayoutScatteredRack(t *testing.T) {
	p := planSite()
	p.baie(6, 12, "Rack C")
	p.baie(8, 12, "Rack C")
	p.eq(20, "sw-annex", "switch", 8)
	p.eq(21, "ap-annex", "borne", 1)
	p.baie(20, 12, "Rack C")
	p.relier(20, 1, FaceAvant, 21, 1, FaceAvant)
	topo := p.topologie()
	if len(topo.Arbres) != 2 {
		t.Fatalf("%d arbres", len(topo.Arbres))
	}
	verifierPlan(t, topo.Arbres, LayOutTopology(topo.Arbres, "/r/"), 3)
}

// TestTopologyLayoutWithoutRacks: a site without any rack, and a firewall
// outside any rack above a racked switch.
func TestTopologyLayoutWithoutRacks(t *testing.T) {
	p := planSite()
	for _, id := range []int64{1, 2, 3, 4, 5, 9} {
		p.baie(id, 0, "")
	}
	a := p.topologie().Arbres
	verifierPlan(t, a, LayOutTopology(a, "/r/"), 0)
	q := planSite()
	q.baie(1, 0, "")
	a = q.topologie().Arbres
	verifierPlan(t, a, LayOutTopology(a, "/r/"), 2)
}

// cadres returns the frames of a plan by rack name.
func cadres(l TopologyLayout) map[string]RackFrame {
	m := map[string]RackFrame{}
	for _, c := range l.Racks {
		m[c.Name] = c
	}
	return m
}

// TestTopologyLayoutLevels: rack A feeds racks B and C, rack B feeds rack
// D: three levels, B and C side by side under A, D under B; rack B fed
// twice, its second device entered from the side.
func TestTopologyLayoutLevels(t *testing.T) {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-core-01", "switch", 24)
	p.eq(3, "sw-b", "switch", 24)
	p.eq(4, "sw-c", "switch", 24)
	p.eq(5, "sw-d", "switch", 24)
	p.eq(6, "ap-d", "borne", 1)
	p.eq(7, "sw-b2", "switch", 24)
	p.baie(1, 10, "Rack A")
	p.baie(2, 10, "Rack A")
	p.baie(3, 11, "Rack B")
	p.baie(7, 11, "Rack B")
	p.baie(4, 12, "Rack C")
	p.baie(5, 13, "Rack D")
	p.texte(1, 1, "Arrivée opérateur")
	p.relier(1, 2, FaceAvant, 2, 24, FaceAvant)
	p.relier(2, 1, FaceAvant, 3, 24, FaceAvant)
	p.relier(2, 2, FaceAvant, 4, 24, FaceAvant)
	p.relier(2, 3, FaceAvant, 7, 24, FaceAvant)
	p.relier(3, 1, FaceAvant, 5, 24, FaceAvant)
	p.relier(5, 1, FaceAvant, 6, 1, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 4)
	if len(l.Edges) != 7 {
		t.Errorf("%d liens tracés, 7 attendus", len(l.Edges))
	}
	c := cadres(l)
	if !(c["Rack A"].Y < c["Rack B"].Y && c["Rack B"].Y == c["Rack C"].Y && c["Rack C"].Y < c["Rack D"].Y) {
		t.Errorf("niveaux : %+v", c)
	}
	if c["Rack B"].X > c["Rack C"].X {
		t.Errorf("B à droite de C : %+v", c)
	}
	// A rack linked to by a rack other than its feeder: that link becomes
	// "also linked to" on the device, instead of a line going back up.
	p.eq(8, "sw-c2", "switch", 24)
	p.baie(8, 12, "Rack C")
	p.relier(5, 2, FaceAvant, 8, 24, FaceAvant)
	a = p.topologie().Arbres
	l = LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 4)
	if len(l.Edges) != 7 {
		t.Errorf("%d liens tracés, 7 attendus", len(l.Edges))
	}
	for _, n := range l.Nodes {
		if n.ID == 8 && (len(n.Aussi) != 1 || n.Aussi[0].VersID != 5 || n.Aussi[0].Ports() != "2 ↔ 24" || n.Lien.Ports() != "") {
			t.Errorf("sw-c2 : %+v / %+v", n.Lien, n.Aussi)
		}
	}
	// The trees themselves are untouched.
	var c2 func(n NoeudTopo) bool
	c2 = func(n NoeudTopo) bool {
		if n.ID == 8 {
			return len(n.Aussi) == 0 && n.Lien.Ports() == "2 ↔ 24"
		}
		return slices.ContainsFunc(n.Enfants, c2)
	}
	if !c2(a[0]) {
		t.Error("les arbres ont changé")
	}
}

// TestTopologyLayoutFourRacks: rack A feeds four racks: one level under
// it, A centred over them.
func TestTopologyLayoutFourRacks(t *testing.T) {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-core-01", "switch", 24)
	p.baie(1, 10, "Rack A")
	p.baie(2, 10, "Rack A")
	p.relier(1, 2, FaceAvant, 2, 24, FaceAvant)
	for k := int64(0); k < 4; k++ {
		p.eq(3+k, "sw-"+string(rune('b'+k)), "switch", 24)
		p.baie(3+k, 11+k, "Rack "+string(rune('B'+k)))
		p.relier(2, int(1+k), FaceAvant, 3+k, 24, FaceAvant)
		p.eq(10+k, "ap-"+string(rune('b'+k)), "borne", 1)
		p.relier(3+k, 1, FaceAvant, 10+k, 1, FaceAvant)
	}
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 5)
	if len(l.Edges) != 9 {
		t.Errorf("%d liens tracés, 9 attendus", len(l.Edges))
	}
	c := cadres(l)
	gauche, droite := c["Rack B"], c["Rack E"]
	for _, n := range []string{"Rack B", "Rack C", "Rack D", "Rack E"} {
		if c[n].Y != gauche.Y || c[n].Y <= c["Rack A"].Y {
			t.Errorf("%s : %+v", n, c)
		}
	}
	if !(gauche.X < c["Rack C"].X && c["Rack C"].X < c["Rack D"].X && c["Rack D"].X < droite.X) {
		t.Errorf("ordre : %+v", c)
	}
	milieu := c["Rack A"].X + c["Rack A"].W/2
	if d := milieu - (gauche.X+droite.X+droite.W)/2; d < -topoGapX || d > topoGapX {
		t.Errorf("A pas centré sur ses baies : écart %d", d)
	}
}

// TestTopologyLayoutRackFeedsOutside: a chain out of any rack feeds two
// racks and loose switches; a rack feeds a loose switch. The link out of
// the rack keeps clear of the boxes next to it.
func TestTopologyLayoutRackFeedsOutside(t *testing.T) {
	var p plan
	p.eq(1, "sw-a", "switch", 24)
	p.eq(2, "sw-b", "switch", 24)
	p.eq(3, "sw-core", "switch", 24)
	p.relier(1, 1, FaceAvant, 2, 24, FaceAvant)
	p.relier(2, 1, FaceAvant, 3, 24, FaceAvant)
	for k := int64(0); k < 9; k++ {
		p.eq(4+k, "idf-0"+string(rune('1'+k)), "switch", 24)
		p.relier(3, int(1+k), FaceAvant, 4+k, 24, FaceAvant)
	}
	p.baie(4, 10, "Rack 1")
	p.baie(5, 11, "Rack 2")
	p.eq(20, "node-x", "switch", 24)
	p.relier(5, 1, FaceAvant, 20, 24, FaceAvant)
	p.eq(21, "node-y", "switch", 24)
	p.relier(11, 1, FaceAvant, 21, 24, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 2)
	if len(l.Edges) != 13 {
		t.Errorf("%d liens tracés, 13 attendus", len(l.Edges))
	}
}

// planChaine is an upstream chain fw-01 → sw-a → sw-b → sw-core, sw-core
// feeding six switches, two of them in racks.
func planChaine() plan {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-a", "switch", 24)
	p.eq(3, "sw-b", "switch", 24)
	p.eq(4, "sw-core", "switch", 24)
	p.relier(1, 1, FaceAvant, 2, 24, FaceAvant)
	p.relier(2, 1, FaceAvant, 3, 24, FaceAvant)
	p.relier(3, 1, FaceAvant, 4, 24, FaceAvant)
	for k := int64(0); k < 6; k++ {
		p.eq(5+k, "idf-0"+string(rune('1'+k)), "switch", 24)
		p.relier(4, int(1+k), FaceAvant, 5+k, 24, FaceAvant)
	}
	p.baie(5, 10, "Rack 1")
	p.baie(6, 11, "Rack 2")
	return p
}

// noeuds returns the nodes of a plan by name.
func noeuds(l TopologyLayout) map[string]PlacedNode {
	m := map[string]PlacedNode{}
	for _, n := range l.Nodes {
		m[n.Nom+n.Texte] = n
	}
	return m
}

// verifierACote checks that n stands right of the upstream box p, its top
// within p's height, linked to it by a short path that never goes below
// n's top: no lane down to the bands under the upstream rows.
func verifierACote(t *testing.T, l TopologyLayout, p, n PlacedNode) {
	t.Helper()
	if n.X < p.X+topoNodeW || n.Y < p.Y || n.Y >= p.Y+p.H {
		t.Errorf("%s (%d, %d) pas à droite de %s (%d, %d, h %d)", n.Nom, n.X, n.Y, p.Nom, p.X, p.Y, p.H)
	}
	vu := false
	for _, e := range l.Edges {
		if e.To != n.N {
			continue
		}
		vu = true
		if e.From != p.N {
			t.Errorf("lien vers %s : ne vient pas de %s", n.Nom, p.Nom)
		}
		pts := points(t, e.D)
		if a := pts[0]; a[0] != p.X+topoNodeW {
			t.Errorf("lien vers %s %q : ne part pas du flanc droit de %s", n.Nom, e.D, p.Nom)
		}
		if len(pts) > 3 {
			t.Errorf("lien vers %s %q : pas un trait court", n.Nom, e.D)
		}
		for _, q := range pts {
			if q[1] > n.Y || q[0] < p.X+topoNodeW || q[0] > n.X+topoNodeW {
				t.Errorf("lien vers %s %q : sort de l'espace entre les deux boîtes", n.Nom, e.D)
				break
			}
		}
	}
	if !vu {
		t.Errorf("pas de lien vers %s", n.Nom)
	}
}

// TestTopologyLayoutUpstreamSideExit: an upstream switch with upstream
// boxes under it also feeds a loose switch: that switch stands beside it,
// on its row, linked by a short line, not down in the last column along
// the trunk of the boxes below.
func TestTopologyLayoutUpstreamSideExit(t *testing.T) {
	p := planChaine()
	p.eq(20, "sw-direct", "switch", 24)
	p.relier(2, 2, FaceAvant, 20, 24, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 2)
	m := noeuds(l)
	verifierACote(t, l, m["sw-a"], m["sw-direct"])
	if d, b := m["sw-direct"], m["sw-b"]; d.Y+d.H > b.Y {
		t.Errorf("sw-direct descend sur la rangée de sw-b")
	}
}

// TestTopologyLayoutUpstreamSideTrees: two loose switches on one upstream
// box with upstream rows under it, the second with two children: side by
// side right of it, the children stacked under their parent, the rows
// below pushed down to make room.
func TestTopologyLayoutUpstreamSideTrees(t *testing.T) {
	p := planChaine()
	p.eq(20, "sw-direct", "switch", 24)
	p.eq(21, "sw-direct-2", "switch", 24)
	p.eq(22, "sw-leaf-1", "switch", 8)
	p.eq(23, "sw-leaf-2", "switch", 8)
	p.relier(2, 2, FaceAvant, 20, 24, FaceAvant)
	p.relier(2, 3, FaceAvant, 21, 24, FaceAvant)
	p.relier(21, 1, FaceAvant, 22, 8, FaceAvant)
	p.relier(21, 2, FaceAvant, 23, 8, FaceAvant)
	// sw-core's own loose switch stays as it was: in the last column.
	p.eq(24, "sw-core-loose", "switch", 8)
	p.relier(4, 20, FaceAvant, 24, 8, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 2)
	if len(l.Edges) != 14 {
		t.Errorf("%d liens tracés, 14 attendus", len(l.Edges))
	}
	m := noeuds(l)
	src, d1, d2 := m["sw-a"], m["sw-direct"], m["sw-direct-2"]
	verifierACote(t, l, src, d1)
	verifierACote(t, l, src, d2)
	if d2.X < d1.X+topoNodeW {
		t.Errorf("sw-direct-2 (%d) pas à droite de sw-direct (%d)", d2.X, d1.X)
	}
	for _, f := range []string{"sw-leaf-1", "sw-leaf-2"} {
		n := m[f]
		if n.X != d2.X+topoIndent || n.Y <= d2.Y {
			t.Errorf("%s (%d, %d) pas empilé sous sw-direct-2 (%d, %d)", f, n.X, n.Y, d2.X, d2.Y)
		}
		if n.Y+n.H > m["sw-b"].Y {
			t.Errorf("%s descend sur la rangée de sw-b", f)
		}
	}
	if m["sw-leaf-2"].Y <= m["sw-leaf-1"].Y {
		t.Error("feuilles dans le désordre")
	}
	// The last upstream box's loose switch: below the upstream rows.
	if n := m["sw-core-loose"]; n.Y <= m["sw-core"].Y+m["sw-core"].H {
		t.Errorf("sw-core-loose pas sous les rangées amont")
	}
}

// TestTopologyLayoutUpstreamSideRack: an upstream box with upstream rows
// under it feeding a racked switch still leaves by its left side, down a
// lane left of those rows; its loose switch stands beside it.
func TestTopologyLayoutUpstreamSideRack(t *testing.T) {
	p := planChaine()
	p.eq(20, "sw-direct", "switch", 24)
	p.relier(2, 2, FaceAvant, 20, 24, FaceAvant)
	p.eq(25, "sw-racked", "switch", 24)
	p.baie(25, 12, "Rack 3")
	p.relier(2, 3, FaceAvant, 25, 24, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 3)
	m := noeuds(l)
	src := m["sw-a"]
	verifierACote(t, l, src, m["sw-direct"])
	vu := false
	for _, e := range l.Edges {
		if e.To == m["sw-racked"].N {
			vu = true
			if !strings.HasPrefix(e.D, fmt.Sprintf("M%d %dH", src.X, src.Y+src.H/2)) {
				t.Errorf("lien vers sw-racked %q : ne part pas du flanc gauche de sw-a", e.D)
			}
		}
	}
	if !vu {
		t.Error("pas de lien vers sw-racked")
	}
}

// TestTopologyLayoutThroughAHall: a switch outside any rack, under rack A,
// feeds rack B: B one level under A, the link going down.
func TestTopologyLayoutThroughAHall(t *testing.T) {
	var p plan
	p.eq(1, "fw-01", "pare-feu", 4)
	p.eq(2, "sw-core-01", "switch", 24)
	p.eq(3, "sw-hall", "switch", 8)
	p.eq(4, "ap-hall", "borne", 1)
	p.eq(5, "sw-b", "switch", 24)
	p.eq(6, "ap-b", "borne", 1)
	p.baie(1, 10, "Rack A")
	p.baie(2, 10, "Rack A")
	p.baie(5, 11, "Rack B")
	p.relier(1, 2, FaceAvant, 2, 24, FaceAvant)
	p.relier(2, 1, FaceAvant, 3, 8, FaceAvant)
	p.relier(3, 1, FaceAvant, 4, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 5, 24, FaceAvant)
	p.relier(5, 1, FaceAvant, 6, 1, FaceAvant)
	a := p.topologie().Arbres
	l := LayOutTopology(a, "/r/")
	verifierPlan(t, a, l, 2)
	if len(l.Edges) != 5 {
		t.Errorf("%d liens tracés, 5 attendus", len(l.Edges))
	}
}

// niveauxBaies returns the rack tree of a topology: the rack that feeds
// each rack (0: none) and its level. A rack hangs under the rack of the
// nearest racked ancestor of its device closest to the root (the first in
// the walk on a tie); a rack fed by none is on level 0.
func niveauxBaies(arbres []NoeudTopo) (parent, niveau map[int64]int64) {
	parent, niveau = map[int64]int64{}, map[int64]int64{}
	prof := map[int64]int{}
	var marcher func(n NoeudTopo, d int, amont int64)
	marcher = func(n NoeudTopo, d int, amont int64) {
		if n.Texte == "" && n.BaieID != 0 {
			if p, vu := prof[n.BaieID]; !vu || d < p {
				prof[n.BaieID], parent[n.BaieID] = d, amont
			}
			amont = n.BaieID
		}
		for _, e := range n.Enfants {
			marcher(e, d+1, amont)
		}
	}
	for _, a := range arbres {
		marcher(a, 0, 0)
	}
	var niv func(b int64) int64
	niv = func(b int64) int64 {
		if parent[b] == 0 {
			return 0
		}
		return niv(parent[b]) + 1
	}
	for b := range parent {
		niveau[b] = niv(b)
	}
	return parent, niveau
}

// verifierPlan checks a plan: nodes inside it and apart; one frame per
// rack (nbBaies), holding each device of its rack and no other node, apart
// from each other; the racks in levels (niveauxBaies), the frames of a
// level starting on the same line, each level strictly below the one
// above, a rack over the racks it feeds; each edge from the side of a
// node to the side of another, never going up, crossing no box and no
// frame but those of its ends.
func verifierPlan(t *testing.T, arbres []NoeudTopo, l TopologyLayout, nbBaies int) {
	t.Helper()
	for i, a := range l.Nodes {
		if a.X < 0 || a.Y < 0 || a.X+topoNodeW > l.Width || a.Y+a.H > l.Height {
			t.Errorf("%s%s hors du plan", a.Nom, a.Texte)
		}
		for _, b := range l.Nodes[i+1:] {
			if boite(a).chevauche(boite(b)) {
				t.Errorf("%s chevauche %s", a.Nom+a.Texte, b.Nom+b.Texte)
			}
		}
	}
	if len(l.Racks) != nbBaies {
		t.Errorf("%d cadres, %d attendus : %+v", len(l.Racks), nbBaies, l.Racks)
	}
	parent, niveau := niveauxBaies(arbres)
	for i, c := range l.Racks {
		cadre := rect{c.X, c.Y, c.W, c.H}
		for _, d := range l.Racks {
			switch {
			case niveau[d.ID] == niveau[c.ID] && d.Y != c.Y:
				t.Errorf("niveau %d : cadre %s à %d, %s à %d", niveau[c.ID], c.Name, c.Y, d.Name, d.Y)
			case niveau[d.ID] > niveau[c.ID] && d.Y <= c.Y+c.H:
				t.Errorf("cadre %s (niveau %d) pas sous %s (niveau %d)", d.Name, niveau[d.ID], c.Name, niveau[c.ID])
			}
		}
		// Over the racks it feeds: its middle within their span.
		g, d := l.Width, 0
		for _, k := range l.Racks {
			if parent[k.ID] == c.ID {
				g, d = min(g, k.X), max(d, k.X+k.W)
			}
		}
		if m := c.X + c.W/2; d > 0 && (m < g || m > d) {
			t.Errorf("cadre %s (milieu %d) pas au-dessus des baies qu'elle alimente (%d à %d)", c.Name, m, g, d)
		}
		for _, n := range l.Nodes {
			dedans := n.Texte == "" && n.BaieID == c.ID
			if dedans && !cadre.contient(boite(n)) {
				t.Errorf("%s hors du cadre %s", n.Nom, c.Name)
			}
			if !dedans && cadre.chevauche(boite(n)) {
				t.Errorf("%s%s dans le cadre %s", n.Nom, n.Texte, c.Name)
			}
		}
		for _, d := range l.Racks[i+1:] {
			if cadre.chevauche(rect{d.X, d.Y, d.W, d.H}) {
				t.Errorf("cadres %s et %s se chevauchent", c.Name, d.Name)
			}
			if c.ID == d.ID {
				t.Errorf("baie %s en deux cadres", c.Name)
			}
		}
	}
	// bord returns the node whose side holds (x, y).
	bord := func(x, y int) (PlacedNode, bool) {
		for _, n := range l.Nodes {
			dansX, dansY := x >= n.X && x <= n.X+topoNodeW, y >= n.Y && y <= n.Y+n.H
			if dansX && (y == n.Y || y == n.Y+n.H) || dansY && (x == n.X || x == n.X+topoNodeW) {
				return n, true
			}
		}
		return PlacedNode{}, false
	}
	for _, e := range l.Edges {
		d := e.D
		pts := points(t, d)
		a, okA := bord(pts[0][0], pts[0][1])
		z, okZ := bord(pts[len(pts)-1][0], pts[len(pts)-1][1])
		if !okA || !okZ {
			t.Errorf("lien %q : pas d'un bord de boîte à un autre", d)
		} else if a.N != e.From || z.N != e.To {
			t.Errorf("lien %q : de %s à %s, pas de %d à %d", d, a.Nom+a.Texte, z.Nom+z.Texte, e.From, e.To)
		}
		for k := 1; k < len(pts); k++ {
			a, b := pts[k-1], pts[k]
			if b[1] < a[1] {
				t.Errorf("lien %q : remonte", d)
			}
			seg := rect{min(a[0], b[0]), min(a[1], b[1]), max(a[0], b[0]) - min(a[0], b[0]), max(a[1], b[1]) - min(a[1], b[1])}
			for _, n := range l.Nodes {
				// The interior of the box: a segment along its edge does
				// not cross it.
				in := rect{n.X + 1, n.Y + 1, topoNodeW - 2, n.H - 2}
				// Any other box: the link keeps clear of its edges too.
				if n.N != e.From && n.N != e.To {
					in = rect{n.X - 4, n.Y - 4, topoNodeW + 8, n.H + 8}
				}
				if seg.x <= in.x+in.w && in.x <= seg.x+seg.w && seg.y <= in.y+in.h && in.y <= seg.y+seg.h {
					t.Errorf("lien %q traverse %s%s", d, n.Nom, n.Texte)
				}
			}
		}
		for _, c := range l.Racks {
			bout := func(n PlacedNode) bool { return n.Texte == "" && n.BaieID == c.ID }
			if bout(a) || bout(z) {
				continue
			}
			in := rect{c.X + 1, c.Y + 1, c.W - 2, c.H - 2}
			for k := 1; k < len(pts); k++ {
				p, q := pts[k-1], pts[k]
				seg := rect{min(p[0], q[0]), min(p[1], q[1]), max(p[0], q[0]) - min(p[0], q[0]), max(p[1], q[1]) - min(p[1], q[1])}
				if seg.x <= in.x+in.w && in.x <= seg.x+seg.w && seg.y <= in.y+in.h && in.y <= seg.y+seg.h {
					t.Errorf("lien %q traverse le cadre %s", d, c.Name)
				}
			}
		}
	}
	// Two links from two boxes never share a stretch of line: one would
	// read as coming from the other's box.
	type troncon struct {
		from   int
		seg    rect
		d      string
		vertic bool
	}
	var tr []troncon
	for _, e := range l.Edges {
		pts := points(t, e.D)
		for k := 1; k < len(pts); k++ {
			p, q := pts[k-1], pts[k]
			seg := rect{min(p[0], q[0]), min(p[1], q[1]), max(p[0], q[0]) - min(p[0], q[0]), max(p[1], q[1]) - min(p[1], q[1])}
			if seg.w == 0 && seg.h == 0 {
				continue
			}
			tr = append(tr, troncon{e.From, seg, e.D, seg.w == 0})
		}
	}
	for i, a := range tr {
		for _, b := range tr[i+1:] {
			if a.from == b.from || a.vertic != b.vertic {
				continue
			}
			commun := a.vertic && a.seg.x == b.seg.x && a.seg.y < b.seg.y+b.seg.h && b.seg.y < a.seg.y+a.seg.h ||
				!a.vertic && a.seg.y == b.seg.y && a.seg.x < b.seg.x+b.seg.w && b.seg.x < a.seg.x+a.seg.w
			if commun {
				t.Errorf("liens %q et %q : un tronçon commun", a.d, b.d)
			}
		}
	}
}

// points returns the corners of an edge path made of M, V and H commands.
func points(t *testing.T, d string) [][2]int {
	t.Helper()
	var pts [][2]int
	var cmd byte
	var nums []int
	lire := func() {
		switch {
		case cmd == 'M' && len(nums) == 2:
			pts = append(pts, [2]int{nums[0], nums[1]})
		case cmd == 'V' && len(nums) == 1 && len(pts) > 0:
			pts = append(pts, [2]int{pts[len(pts)-1][0], nums[0]})
		case cmd == 'H' && len(nums) == 1 && len(pts) > 0:
			pts = append(pts, [2]int{nums[0], pts[len(pts)-1][1]})
		default:
			t.Fatalf("chemin %q", d)
		}
	}
	for i := 0; i < len(d); {
		c := d[i]
		switch {
		case c == 'M' || c == 'V' || c == 'H':
			if cmd != 0 {
				lire()
			}
			cmd, nums = c, nil
			i++
		case c == ' ':
			i++
		default:
			j := i
			for j < len(d) && (d[j] >= '0' && d[j] <= '9' || d[j] == '-') {
				j++
			}
			n, err := strconv.Atoi(d[i:j])
			if err != nil {
				t.Fatalf("chemin %q", d)
			}
			nums = append(nums, n)
			i = j
		}
	}
	lire()
	return pts
}

// TestTopologyWithoutClients: without the clients, the access points go,
// with the links that name them and the counts of other clients; an
// access point that leads to more infrastructure stays.
func TestTopologyWithoutClients(t *testing.T) {
	p := planSite()
	p.eq(30, "ap-relay", "borne", 2)
	p.eq(31, "sw-shed", "switch", 8)
	p.eq(32, "ap-alone", "borne", 1)
	p.relier(5, 3, FaceAvant, 30, 1, FaceAvant)
	p.relier(30, 2, FaceAvant, 31, 1, FaceAvant)
	x := p.topologie().SansClients()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	verifierDessin(t, "sans clients", x.Arbres[0],
		"^ « Arrivée opérateur » [1]\nfw-01\n  sw-core-01 [2 ↔ 24]\n    sw-access-01 [1 ↔ 24]\n    sw-access-02 [2 ↔ 24] via pp-b aussi sw-access-01 [23 ↔ 23]\n      ap-relay [3 ↔ 1]\n        sw-shed [2 ↔ 1]\n")
	if len(x.SansLien) != 0 {
		t.Errorf("sans lien : %+v", x.SansLien)
	}
	// Nothing is lost: the full topology is untouched.
	if y := p.topologie(); compterNoeuds(y.Arbres[0]) != 9 || len(y.SansLien) != 1 {
		t.Errorf("topologie complète : %d nœuds, %d sans lien", compterNoeuds(y.Arbres[0]), len(y.SansLien))
	}
}
