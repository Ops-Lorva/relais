// Package classeur écrit un classeur au format XLSX : des feuilles de
// texte et de nombres, des en-têtes, des liens d'une feuille à l'autre.
// Juste ce qu'il faut pour remettre une documentation, sans dépendance.
package classeur

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Styles d'une cellule.
const (
	Normal = iota
	Entete
	Titre
	Lien
	Discret
	Section   // bandeau de section
	Chiffre   // grand nombre d'une tuile
	Etiquette // libellé d'une tuile
	Occupe    // unité de baie occupée
	Reserve   // unité de baie réservée
	Libre     // unité de baie libre
	Case      // cellule de tableau
	CasePaire // cellule de tableau, ligne paire
	LienCase  // lien dans un tableau
	LienPaire // lien dans un tableau, ligne paire
	nombreStyles
)

// Cellule : un texte, ou un nombre entier si Nombre. Vers : le nom d'une
// feuille du classeur vers laquelle la cellule est un lien.
type Cellule struct {
	Texte  string
	Nombre bool
	Style  int
	Vers   string
}

// Feuille est une feuille du classeur.
type Feuille struct {
	Nom      string
	Largeurs []float64 // en caractères, par colonne ; 0 : par défaut
	Onglet   string    // couleur de l'onglet, RRGGBB
	lignes   [][]Cellule
	hauteurs map[int]float64
	fige     int      // lignes figées en haut
	filtre   string   // plage du filtre
	barres   []string // plages en barres de 0 à 100
}

// Classeur est un classeur en construction.
type Classeur struct {
	feuilles []*Feuille
	noms     map[string]bool
}

// Nouveau rend un classeur vide.
func Nouveau() *Classeur { return &Classeur{noms: map[string]bool{}} }

// Feuille ajoute une feuille. Son nom est ramené à ce qu'un tableur
// accepte (31 caractères, sans []:*?/\) et rendu unique.
func (c *Classeur) Feuille(nom string, largeurs ...float64) *Feuille {
	nom = strings.TrimSpace(strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) || r < 0x20 {
			return ' '
		}
		return r
	}, nom))
	nom = strings.Trim(nom, "'")
	if nom == "" {
		nom = "Feuille"
	}
	couper := func(s string, n int) string {
		if r := []rune(s); len(r) > n {
			return strings.TrimSpace(string(r[:n]))
		}
		return s
	}
	base := couper(nom, 31)
	nom = base
	for k := 2; c.noms[strings.ToLower(nom)]; k++ {
		suffixe := " (" + strconv.Itoa(k) + ")"
		nom = couper(base, 31-len(suffixe)) + suffixe
	}
	c.noms[strings.ToLower(nom)] = true
	f := &Feuille{Nom: nom, Largeurs: largeurs}
	c.feuilles = append(c.feuilles, f)
	return f
}

// Ligne ajoute une ligne de cellules.
func (f *Feuille) Ligne(cellules ...Cellule) { f.lignes = append(f.lignes, cellules) }

// Textes ajoute une ligne de textes au style donné.
func (f *Feuille) Textes(style int, textes ...string) {
	l := make([]Cellule, len(textes))
	for k, t := range textes {
		l[k] = Cellule{Texte: t, Style: style}
	}
	f.lignes = append(f.lignes, l)
}

// Vide ajoute une ligne vide.
func (f *Feuille) Vide() { f.lignes = append(f.lignes, nil) }

// Hauteur fixe la hauteur, en points, de la dernière ligne ajoutée.
func (f *Feuille) Hauteur(points float64) {
	if f.hauteurs == nil {
		f.hauteurs = map[int]float64{}
	}
	f.hauteurs[len(f.lignes)] = points
}

// Table ajoute un tableau : ses en-têtes, puis ses lignes, bordées, une
// sur deux teintée. Une cellule au style posé le garde. Le premier
// tableau d'une feuille reçoit un filtre ; s'il commence dans les trois
// premières lignes, ses en-têtes restent à l'écran. Rend le numéro de sa
// première ligne de données.
func (f *Feuille) Table(entetes []string, lignes [][]Cellule) int {
	f.Textes(Entete, entetes...)
	tete := len(f.lignes)
	if f.filtre == "" && len(lignes) > 0 {
		f.filtre = "A" + strconv.Itoa(tete) + ":" + colonne(len(entetes)-1) + strconv.Itoa(tete+len(lignes))
		if tete <= 3 {
			f.fige = tete
		}
	}
	for n, l := range lignes {
		for len(l) < len(entetes) {
			l = append(l, Cellule{})
		}
		for k := range l {
			switch l[k].Style {
			case Normal:
				l[k].Style = Case + n%2
			case Lien:
				l[k].Style = LienCase + n%2
			}
		}
		f.lignes = append(f.lignes, l)
	}
	return tete + 1
}

// Barres montre en barres, de 0 à 100, les nombres de la colonne (0 : A)
// entre deux lignes.
func (f *Feuille) Barres(col, de, a int) {
	if a >= de {
		f.barres = append(f.barres, colonne(col)+strconv.Itoa(de)+":"+colonne(col)+strconv.Itoa(a))
	}
}

// T, N : une cellule de texte, une cellule de nombre entier.
func T(texte string) Cellule { return Cellule{Texte: texte} }
func N(n int) Cellule        { return Cellule{Texte: strconv.Itoa(n), Nombre: true} }

// colonne rend la lettre de la colonne k (0 : A).
func colonne(k int) string {
	s := ""
	for k >= 0 {
		s = string(rune('A'+k%26)) + s
		k = k/26 - 1
	}
	return s
}

// texte échappe s pour XML, sans les caractères qu'XML 1.0 refuse.
func texte(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r != 0xFFFE && r != 0xFFFF) {
			return r
		}
		return -1
	}, s)
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

const enTete = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// style décrit un style de cellule.
type style struct {
	gras, souligne bool
	taille         int
	couleur, fond  string // RRGGBB
	bord, centre   bool
}

var lesStyles = [nombreStyles]style{
	Normal:    {},
	Entete:    {gras: true, couleur: "FFFFFF", fond: "1F2933", bord: true},
	Titre:     {gras: true, taille: 18, couleur: "1F2933"},
	Lien:      {souligne: true, couleur: "0563C1"},
	Discret:   {couleur: "777777"},
	Section:   {gras: true, taille: 12, couleur: "FFFFFF", fond: "3B6FD9"},
	Chiffre:   {gras: true, taille: 20, couleur: "3B6FD9", fond: "EEF3FC", centre: true},
	Etiquette: {taille: 10, couleur: "5B6B7F", fond: "EEF3FC", centre: true},
	Occupe:    {fond: "DCE8FB", bord: true},
	Reserve:   {fond: "FDF0CF", bord: true},
	Libre:     {couleur: "9AA5B1", bord: true},
	Case:      {bord: true},
	CasePaire: {fond: "F5F7FA", bord: true},
	LienCase:  {souligne: true, couleur: "0563C1", bord: true},
	LienPaire: {souligne: true, couleur: "0563C1", fond: "F5F7FA", bord: true},
}

// feuilleStyles rend xl/styles.xml : une police et un fond par style.
func feuilleStyles() string {
	var polices, fonds, xfs strings.Builder
	for k, x := range lesStyles {
		polices.WriteString("<font>")
		if x.gras {
			polices.WriteString("<b/>")
		}
		if x.souligne {
			polices.WriteString("<u/>")
		}
		taille := x.taille
		if taille == 0 {
			taille = 11
		}
		fmt.Fprintf(&polices, `<sz val="%d"/>`, taille)
		if x.couleur != "" {
			fmt.Fprintf(&polices, `<color rgb="FF%s"/>`, x.couleur)
		}
		polices.WriteString(`<name val="Calibri"/></font>`)
		fond := 0
		if x.fond != "" {
			fond = k + 2
		}
		// Les deux premiers fonds sont imposés par le format.
		if x.fond != "" {
			fmt.Fprintf(&fonds, `<fill><patternFill patternType="solid"><fgColor rgb="FF%s"/><bgColor indexed="64"/></patternFill></fill>`, x.fond)
		} else {
			fonds.WriteString(`<fill><patternFill patternType="none"/></fill>`)
		}
		bord := 0
		if x.bord {
			bord = 1
		}
		fmt.Fprintf(&xfs, `<xf numFmtId="0" fontId="%d" fillId="%d" borderId="%d" xfId="0" applyFont="1" applyFill="1" applyBorder="1"`, k, fond, bord)
		if x.centre {
			xfs.WriteString(` applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`)
		} else {
			xfs.WriteString(` applyAlignment="1"><alignment vertical="center"/></xf>`)
		}
	}
	trait := `<left style="thin"><color rgb="FFD5DAE1"/></left><right style="thin"><color rgb="FFD5DAE1"/></right><top style="thin"><color rgb="FFD5DAE1"/></top><bottom style="thin"><color rgb="FFD5DAE1"/></bottom><diagonal/>`
	return enTete + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		fmt.Sprintf(`<fonts count="%d">`, nombreStyles) + polices.String() + `</fonts>` +
		fmt.Sprintf(`<fills count="%d">`, nombreStyles+2) + `<fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill>` + fonds.String() + `</fills>` +
		`<borders count="2"><border><left/><right/><top/><bottom/><diagonal/></border><border>` + trait + `</border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		fmt.Sprintf(`<cellXfs count="%d">`, nombreStyles) + xfs.String() + `</cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`</styleSheet>`
}

func (f *Feuille) xml() string {
	var b strings.Builder
	b.WriteString(enTete + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if f.Onglet != "" {
		fmt.Fprintf(&b, `<sheetPr><tabColor rgb="FF%s"/></sheetPr>`, f.Onglet)
	}
	if f.fige > 0 {
		fmt.Fprintf(&b, `<sheetViews><sheetView workbookViewId="0"><pane ySplit="%d" topLeftCell="A%d" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`, f.fige, f.fige+1)
	}
	if len(f.Largeurs) > 0 {
		b.WriteString("<cols>")
		for k, l := range f.Largeurs {
			if l > 0 {
				fmt.Fprintf(&b, `<col min="%d" max="%d" width="%g" customWidth="1"/>`, k+1, k+1, l)
			}
		}
		b.WriteString("</cols>")
	}
	b.WriteString("<sheetData>")
	var liens strings.Builder
	for n, ligne := range f.lignes {
		if h, ok := f.hauteurs[n+1]; ok {
			fmt.Fprintf(&b, `<row r="%d" ht="%g" customHeight="1">`, n+1, h)
		} else {
			fmt.Fprintf(&b, `<row r="%d">`, n+1)
		}
		for k, c := range ligne {
			if c.Texte == "" && c.Style == Normal {
				continue
			}
			ref := colonne(k) + strconv.Itoa(n+1)
			if c.Texte == "" {
				fmt.Fprintf(&b, `<c r="%s" s="%d"/>`, ref, c.Style)
			} else if c.Nombre {
				fmt.Fprintf(&b, `<c r="%s" s="%d"><v>%s</v></c>`, ref, c.Style, texte(c.Texte))
			} else {
				fmt.Fprintf(&b, `<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, c.Style, texte(c.Texte))
			}
			if c.Vers != "" {
				fmt.Fprintf(&liens, `<hyperlink ref="%s" location="%s" display="%s"/>`, ref,
					texte("'"+strings.ReplaceAll(c.Vers, "'", "''")+"'!A1"), texte(c.Texte))
			}
		}
		b.WriteString("</row>")
	}
	b.WriteString("</sheetData>")
	if f.filtre != "" {
		fmt.Fprintf(&b, `<autoFilter ref="%s"/>`, f.filtre)
	}
	for k, plage := range f.barres {
		fmt.Fprintf(&b, `<conditionalFormatting sqref="%s"><cfRule type="dataBar" priority="%d"><dataBar><cfvo type="num" val="0"/><cfvo type="num" val="100"/><color rgb="FF3B6FD9"/></dataBar></cfRule></conditionalFormatting>`, plage, k+1)
	}
	if liens.Len() > 0 {
		b.WriteString("<hyperlinks>" + liens.String() + "</hyperlinks>")
	}
	b.WriteString("</worksheet>")
	return b.String()
}

func definis(noms string) string {
	if noms == "" {
		return ""
	}
	return "<definedNames>" + noms + "</definedNames>"
}

// Ecrire écrit le classeur dans w.
func (c *Classeur) Ecrire(w io.Writer) error {
	z := zip.NewWriter(w)
	poser := func(nom, contenu string) error {
		f, err := z.Create(nom)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, contenu)
		return err
	}
	var types, feuilles, rels, noms strings.Builder
	for k, f := range c.feuilles {
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, k+1)
		fmt.Fprintf(&feuilles, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, texte(f.Nom), k+1, k+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, k+1, k+1)
		if f.filtre != "" {
			de, a, _ := strings.Cut(f.filtre, ":")
			absolu := func(ref string) string {
				n := strings.IndexAny(ref, "0123456789")
				return "$" + ref[:n] + "$" + ref[n:]
			}
			fmt.Fprintf(&noms, `<definedName name="_xlnm._FilterDatabase" localSheetId="%d" hidden="1">%s</definedName>`, k,
				texte("'"+strings.ReplaceAll(f.Nom, "'", "''")+"'!"+absolu(de)+":"+absolu(a)))
		}
	}
	fichiers := []struct{ nom, contenu string }{
		{"[Content_Types].xml", enTete + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + types.String() + `</Types>`},
		{"_rels/.rels", enTete + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", enTete + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets>` + feuilles.String() + `</sheets>` + definis(noms.String()) + `</workbook>`},
		{"xl/_rels/workbook.xml.rels", enTete + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
			fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`, len(c.feuilles)+1)},
		{"xl/styles.xml", feuilleStyles()},
	}
	for k, f := range c.feuilles {
		fichiers = append(fichiers, struct{ nom, contenu string }{fmt.Sprintf("xl/worksheets/sheet%d.xml", k+1), f.xml()})
	}
	for _, f := range fichiers {
		if err := poser(f.nom, f.contenu); err != nil {
			return err
		}
	}
	return z.Close()
}
