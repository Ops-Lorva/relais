package docsite

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// plan est un site d'essai pour la topologie : ses équipements et leurs
// ports, reliés des deux côtés comme ecrirePorts les enregistre.
type plan struct {
	equipements []Equipement
	ports       map[int64][]Port
}

// eq ajoute l'équipement id, de ce type, avec n ports.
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

// relier branche la face fa du port pa de a sur la face fb du port pb de b.
func (p *plan) relier(a int64, pa int, fa string, b int64, pb int, fb string) {
	*p.ports[a][pa-1].lien(fa) = Lien{ID: b, Port: pb, Face: fb}
	*p.ports[b][pb-1].lien(fb) = Lien{ID: a, Port: pa, Face: fa}
}

// texte pose un texte libre sur la face avant du port n de a.
func (p *plan) texte(a int64, n int, texte string) { p.ports[a][n-1].Avant = Lien{Texte: texte} }

func (p *plan) topologie() Topologie { return ConstruireTopologie(p.equipements, p.ports) }

// dessin rend un arbre en lignes indentées : « nom [haut↔bas] », les
// clients, les liens secondaires ; l'amont de la racine en tête.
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

// TestTopologieChaine : pare-feu → switch → borne ; le pare-feu est la
// racine, même s'il n'est pas le plus relié.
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

// TestTopologieRacineSansPareFeu : sans pare-feu ni routeur, la racine est
// l'équipement d'infrastructure le plus relié.
func TestTopologieRacineSansPareFeu(t *testing.T) {
	var p plan
	p.eq(1, "AP-01", "borne", 1)
	p.eq(2, "AP-02", "borne", 1)
	p.eq(3, "SW-CORE", "switch", 8)
	p.eq(4, "SW-A", "switch", 8)
	p.relier(4, 8, FaceAvant, 3, 1, FaceAvant)
	p.relier(4, 1, FaceAvant, 1, 1, FaceAvant)
	p.relier(3, 2, FaceAvant, 2, 1, FaceAvant)
	p.ports[3][2].Avant = Lien{ID: 9, Port: 1, Face: FaceAvant} // équipement absent : ignoré
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	// SW-A et SW-CORE ont deux liens chacun : à égalité, le nom.
	verifierDessin(t, "sans pare-feu", x.Arbres[0], "SW-A\n  AP-01 [1 ↔ 1]\n  SW-CORE [8 ↔ 1]\n    AP-02 [2 ↔ 1]\n")
}

// TestTopologiePanneau : switch → panneau (avant) → panneau (arrière) →
// panneau d'un autre local → switch : un seul lien, entre les switches,
// avec les panneaux traversés et le support.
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
	// Vu de l'autre côté, le même lien : les panneaux dans l'ordre inverse.
	p.eq(5, "FW", "pare-feu", 2)
	p.relier(5, 1, FaceAvant, 4, 24, FaceAvant)
	verifierDessin(t, "panneau, racine en face", p.topologie().Arbres[0],
		"FW\n  SW-B [1 ↔ 24]\n    SW-AGG [1 ↔ 24] via PP-FO-B,PP-FO-A fibre-duplex\n")
}

// TestTopologieCycle : un anneau de switches ne boucle pas ; le lien qui
// ferme l'anneau est secondaire, montré une fois.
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

// TestTopologieDoubleLiaison : deux câbles entre les mêmes switches : un
// lien dans l'arbre, l'autre secondaire.
func TestTopologieDoubleLiaison(t *testing.T) {
	var p plan
	p.eq(1, "SW-AGG", "switch", 24)
	p.eq(2, "SW-B", "switch", 24)
	p.relier(1, 23, FaceAvant, 2, 23, FaceAvant)
	p.relier(1, 24, FaceAvant, 2, 24, FaceAvant)
	x := p.topologie()
	verifierDessin(t, "double", x.Arbres[0], "SW-AGG\n  SW-B [23 ↔ 23] aussi SW-AGG [24 ↔ 24]\n")
}

// TestTopologieIsoleEtClients : les clients ne sont pas des nœuds, comptés
// une fois sur l'équipement qui les porte, panneau traversé ; un
// équipement d'infrastructure sans aucun lien est à part ; un client seul
// ne fait pas d'arbre.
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
	p.relier(1, 4, FaceAvant, 4, 2, FaceAvant) // même client, deux câbles
	p.relier(4, 3, FaceAvant, 7, 1, FaceAvant) // derrière un client : rien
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

// TestTopologieTexteLibre : un texte libre sur un équipement
// d'infrastructure est une extrémité nommée ; sur la racine, il est en
// amont ; derrière un panneau aussi ; sur un client, rien.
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
	p.relier(2, 23, FaceAvant, 3, 2, FaceAvant) // arrière vide : rien
	p.texte(4, 1, "Prise murale 12")
	x := p.topologie()
	if len(x.Arbres) != 1 {
		t.Fatalf("%d arbres", len(x.Arbres))
	}
	verifierDessin(t, "texte", x.Arbres[0], "^ « Arrivée opérateur » [1]\nFW\n  SW [2 ↔ 1]\n    « Fibre colonne B » [24] via PP\n")
	// Seul, un texte libre suffit à faire un arbre.
	var q plan
	q.eq(1, "SW", "switch", 2)
	q.texte(1, 1, "Fibre colonne B")
	if y := q.topologie(); len(y.Arbres) != 1 || len(y.SansLien) != 0 {
		t.Errorf("texte seul : %+v", y)
	}
}

// TestTopologieVide : sans équipement, ou sans lien, rien à dessiner ; les
// arbres de plusieurs îlots, racine pare-feu d'abord.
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

// TestPageTopologie : l'onglet est sur les pages du site et la page se lit
// avec les mêmes droits que les équipements ; vide sans lien ; puis
// l'arbre, nœuds cliquables, clients comptés sans être montrés, et les
// équipements sans lien à part.
func TestPageTopologie(t *testing.T) {
	_, envoyer := hub(t)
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
	corps := envoyer("GET", "/sites/1/topology", nil, "zoe").Body.String()
	contient(t, "arbre", corps, `href="/sites/1/equipment/1"`, `href="/sites/1/equipment/2"`, `href="/sites/1/equipment/4"`, "192.0.2.1",
		`<span class="mono">2 ↔ 24</span>`, "1 client", "Sans lien", `href="/sites/1/equipment/5"`,
		// Le client se lit sous son switch, avec son port.
		`<li><span class="mono">1</span><a href="/sites/1/equipment/3" title="CAM-01">CAM-01</a></li>`)
	exclut(t, "arbre", corps, `<p class="muted">`)
	// L'onglet sur les autres pages du site.
	contient(t, "équipements", envoyer("GET", "/sites/1/equipment", nil, "zoe").Body.String(), `href="/sites/1/topology"`)
	// Site invisible ou inconnu : 404.
	for _, c := range []string{"/sites/2/topology", "/sites/9/topology"} {
		if w := envoyer("GET", c, nil, "marc"); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", c, w.Code)
		}
	}
}
