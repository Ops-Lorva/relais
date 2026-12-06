package menu

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Mise en page commune des écrans du menu, alignée sur le hub : en-tête
// au nom du boîtier sur le ruban, fil d'Ariane et version ; lignes d'état
// à pastille ; entrées groupées, numérotées, repère à droite ; pied de
// page d'aide en gris.

// largeurMax plafonne la largeur utile sur un grand terminal.
const largeurMax = 72

// etat est une ligne d'état à pastille (menu principal).
type etat struct {
	nom, detail string
	ton         ton
}

// morceau de texte et son ton (repère d'une entrée).
type fragment struct {
	texte string
	ton   ton
}

// entree est une ligne à choisir ; repere s'aligne à droite, en gris sauf
// ton contraire.
type entree struct {
	nom    string
	repere []fragment
}

// groupe d'entrées, sous un titre gris (facultatif).
type groupe struct {
	titre   string
	entrees []entree
}

// vue est un écran de choix.
type vue struct {
	titre   string // fil d'Ariane ; vide au menu principal
	etats   []etat
	info    []string
	groupes []groupe
	retour  string // ce que fait « q » : Quitter, Retour
}

// utile rend la largeur d'écriture.
func (m *menu) utile() int {
	cols, _ := m.taille()
	return max(min(cols, largeurMax), 20)
}

// version rend la version de l'agent pour l'en-tête.
func (m *menu) versionAffichee() string {
	v := m.version
	if v != "" && v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

// entete rend la ligne d'en-tête : nom sur le ruban, fil d'Ariane,
// version à droite en gris.
func (m *menu) entete(titre string) string {
	utile := m.utile()
	version := m.versionAffichee()
	place := utile - largeur(version) - 1
	nom := " " + tronquer(m.nom(), max(place-2, 4)) + " "
	fil := ""
	if titre != "" {
		fil = tronquer(" › "+titre, max(place-largeur(nom), 0))
	}
	l := m.st.ruban(nom) + fil
	return l + strings.Repeat(" ", max(1, utile-largeur(nom)-largeur(fil)-largeur(version))) + m.st.teinte(tonAttenue, version)
}

// pied rend le pied de page d'aide, en gris.
func (m *menu) pied(texte string) string {
	return " " + m.st.teinte(tonAttenue, tronquer(texte, m.utile()-1))
}

// piedListe : flèches, Entrée, chiffres, q.
func (m *menu) piedListe(n int, retour string) string {
	morceaux := []string{"↑↓ " + i18n.T(m.langue, "menu.key.enter")}
	switch {
	case n == 1:
		morceaux = append(morceaux, "1")
	case n > 1:
		morceaux = append(morceaux, fmt.Sprintf("1-%d", min(n, 9)))
	}
	morceaux = append(morceaux, "q "+strings.ToLower(retour))
	return strings.Join(morceaux, " · ")
}

var motEtEspaces = regexp.MustCompile(`\s*\S+`)

// plier coupe un texte aux espaces pour tenir en n colonnes, espaces
// intérieurs gardés (colonnes alignées) ; la suite garde le retrait.
func plier(s string, n int) []string {
	if visible(s) <= n || n < 10 {
		return []string{s}
	}
	retrait := len(s) - len(strings.TrimLeft(s, " "))
	if retrait > n/2 {
		retrait = 0
	}
	var mots []string // chaque mot avec les espaces qui le précèdent
	for _, mot := range motEtEspaces.FindAllString(s[retrait:], -1) {
		// Un mot plus long que la ligne (chemin, empreinte) est coupé.
		for r := []rune(mot); len(r) > n-retrait && !strings.Contains(mot, "\x1b"); r = r[n-retrait:] {
			mots = append(mots, string(r[:n-retrait]))
			mot = string(r[n-retrait:])
		}
		mots = append(mots, mot)
	}
	var l []string
	ligne := s[:retrait]
	for _, mot := range mots {
		switch {
		case visible(ligne) == retrait:
			ligne += strings.TrimLeft(mot, " ")
		case visible(ligne)+visible(mot) <= n:
			ligne += mot
		default:
			l = append(l, ligne)
			ligne = strings.Repeat(" ", retrait) + strings.TrimLeft(mot, " ")
		}
	}
	return append(l, ligne)
}

// plierTout plie chaque ligne à la largeur utile.
func (m *menu) plierTout(lignes []string) []string {
	var l []string
	for _, x := range lignes {
		l = append(l, plier(x, m.utile()-1)...)
	}
	return l
}

// rangee est une ligne de la liste : titre de groupe, vide, ou entrée.
type rangee struct {
	texte  string
	entree int // -1 hors entrée
}

// lignesEtat rend les lignes d'état ; condensees : une seule ligne.
func (m *menu) lignesEtat(etats []etat, condensees bool) []string {
	if condensees {
		var l []string
		for _, e := range etats {
			l = append(l, m.st.pastille(e.ton)+" "+e.nom)
		}
		return []string{" " + strings.Join(l, "  ")}
	}
	n := 0
	for _, e := range etats {
		n = max(n, largeur(e.nom))
	}
	var l []string
	for _, e := range etats {
		d := tronquer(e.detail, m.utile()-n-6)
		if e.ton == tonEteint {
			d = m.st.teinte(tonAttenue, d)
		}
		l = append(l, " "+m.st.pastille(e.ton)+" "+completer(e.nom, n+2)+d)
	}
	return l
}

// rangees rend les lignes de la liste.
func (m *menu) rangees(v vue, sel int, titres, espaces bool) []rangee {
	// Colonne des repères : juste après la plus longue entrée.
	numero, nomMax, repMax := 0, 0, 0
	for _, g := range v.groupes {
		for _, e := range g.entrees {
			numero++
			nomMax = max(nomMax, largeur(fmt.Sprintf("%d %s", numero, e.nom)))
			repMax = max(repMax, largeurFragments(e.repere))
		}
	}
	ligne := nomMax
	if repMax > 0 {
		ligne += 4 + repMax
	}
	ligne = min(ligne, m.utile()-2)
	var r []rangee
	numero = 0
	for i, g := range v.groupes {
		if espaces && i > 0 {
			r = append(r, rangee{entree: -1})
		}
		if titres && g.titre != "" {
			r = append(r, rangee{texte: " " + m.st.teinte(tonAttenue, g.titre), entree: -1})
		}
		for _, e := range g.entrees {
			rep := e.repere
			lr := largeurFragments(rep)
			if lr > ligne/2 {
				rep, lr = []fragment{{tronquer(textes(rep), ligne/2), tonAttenue}}, ligne/2
			}
			nom := tronquer(fmt.Sprintf("%d %s", numero+1, e.nom), ligne-lr-min(lr, 2))
			blanc := strings.Repeat(" ", max(0, ligne-largeur(nom)-lr))
			var t string
			switch {
			case numero != sel:
				t = "  " + nom + blanc + m.fragments(rep)
			case m.st.couleurs == 0:
				t = " ▌" + ansiInverse + nom + blanc + textes(rep) + ansiNormal
			default:
				t = " " + m.st.teinte(tonAccent, "▌"+nom) + blanc + m.fragments(rep)
			}
			r = append(r, rangee{texte: t, entree: numero})
			numero++
		}
	}
	return r
}

func largeurFragments(f []fragment) int { return largeur(textes(f)) }

func textes(f []fragment) string {
	var b strings.Builder
	for _, x := range f {
		b.WriteString(x.texte)
	}
	return b.String()
}

// fragments écrit un repère, gris par défaut.
func (m *menu) fragments(f []fragment) string {
	var b strings.Builder
	for _, x := range f {
		t := x.ton
		if t == tonNormal {
			t = tonAttenue
		}
		b.WriteString(m.st.teinte(t, x.texte))
	}
	return b.String()
}

func (v vue) nombre() int {
	n := 0
	for _, g := range v.groupes {
		n += len(g.entrees)
	}
	return n
}

// dessiner écrit la vue, sel choisie, en la resserrant si le terminal
// est bas : sans lignes vides entre groupes, sans titres de groupe, sans
// aération, états sur une ligne ; la liste défile ensuite.
func (m *menu) dessiner(v vue, sel int) {
	_, haut := m.taille()
	info := m.plierTout(v.info)
	titres, espaces, condensees, aere := true, true, false, true
	var r []rangee
	hors := func() int {
		h := 2 // en-tête, pied
		if aere {
			h += 2
		}
		if len(v.etats) > 0 {
			h += len(m.lignesEtat(v.etats, condensees))
			if aere {
				h++
			}
		}
		if len(info) > 0 {
			h += len(info)
			if aere {
				h++
			}
		}
		return h
	}
	for niveau := 0; ; niveau++ {
		r = m.rangees(v, sel, titres, espaces)
		if hors()+len(r) <= haut || niveau == 4 {
			break
		}
		switch niveau {
		case 0:
			espaces = false
		case 1:
			titres = false
		case 2:
			aere = false
		case 3:
			condensees = len(v.etats) > 0
		}
	}
	m.e.ecrire(ansiEffacer)
	m.e.ligne(m.entete(v.titre))
	if aere {
		m.e.ligne("")
	}
	if len(v.etats) > 0 {
		for _, l := range m.lignesEtat(v.etats, condensees) {
			m.e.ligne(l)
		}
		if aere {
			m.e.ligne("")
		}
	}
	for _, l := range info {
		m.e.ligne(l)
	}
	if len(info) > 0 && aere {
		m.e.ligne("")
	}
	// Fenêtre de la liste autour de la ligne choisie.
	place := max(haut-hors(), 3)
	debut := 0
	if len(r) > place {
		for i, x := range r {
			if x.entree == sel {
				debut = max(0, min(i-place/2, len(r)-place))
			}
		}
	}
	for i := debut; i < len(r) && i < debut+place; i++ {
		m.e.ligne(r[i].texte)
	}
	if aere {
		m.e.ligne("")
	}
	m.e.ecrire(m.pied(m.piedListe(v.nombre(), v.retour)))
}

// choisirVue : flèches et Entrée, ou chiffre. Rend faux pour « q »,
// Ctrl-C, Échap ou la fin de l'entrée.
func (m *menu) choisirVue(v vue) (int, bool) {
	sel, n := 0, v.nombre()
	for {
		m.dessiner(v, sel)
		t := m.l.touche()
		switch t.Code {
		case toucheHaut:
			sel = (sel + n - 1) % max(n, 1)
		case toucheBas:
			sel = (sel + 1) % max(n, 1)
		case toucheEntree:
			if n > 0 {
				m.e.ecrire("\r\n")
				return sel, true
			}
		case toucheAnnuler, toucheFin:
			m.e.ecrire("\r\n")
			return -1, false
		case toucheCaractere:
			if t.Rune == 'q' || t.Rune == 'Q' {
				m.e.ecrire("\r\n")
				return -1, false
			}
			if c := int(t.Rune - '0'); c >= 1 && c <= n && c <= 9 {
				m.e.ecrire("\r\n")
				return c - 1, true
			}
		}
	}
}

// choisir affiche une liste numérotée sous des lignes d'information.
func (m *menu) choisir(titre string, info, options []string, retour string) (int, bool) {
	e := make([]entree, len(options))
	for i, o := range options {
		e[i] = entree{nom: o}
	}
	return m.choisirVue(vue{titre: titre, info: info, groupes: []groupe{{entrees: e}}, retour: retour})
}

// tableau aligne des colonnes de texte ; n > 0 coupe chaque ligne à n
// caractères.
func tableau(lignes [][]string, n int) []string {
	var l []int
	for _, x := range lignes {
		for i, c := range x {
			if i >= len(l) {
				l = append(l, 0)
			}
			l[i] = max(l[i], largeur(c))
		}
	}
	r := make([]string, len(lignes))
	for j, x := range lignes {
		var b strings.Builder
		for i, c := range x {
			if i == len(x)-1 {
				b.WriteString(c)
				break
			}
			b.WriteString(completer(c, l[i]+2))
		}
		r[j] = strings.TrimRight(b.String(), " ")
		if n > 0 {
			r[j] = tronquer(r[j], n)
		}
	}
	return r
}
