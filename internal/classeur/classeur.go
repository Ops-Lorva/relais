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
	lignes   [][]Cellule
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

const styles = enTete + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<fonts count="5"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font>` +
	`<font><b/><sz val="15"/><name val="Calibri"/></font><font><u/><sz val="11"/><color rgb="FF0563C1"/><name val="Calibri"/></font>` +
	`<font><sz val="11"/><color rgb="FF777777"/><name val="Calibri"/></font></fonts>` +
	`<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFE7EAEE"/><bgColor indexed="64"/></patternFill></fill></fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="5"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/>` +
	`<xf numFmtId="0" fontId="2" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="0" fontId="3" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="0" fontId="4" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
	`</styleSheet>`

func (f *Feuille) xml() string {
	var b strings.Builder
	b.WriteString(enTete + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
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
		fmt.Fprintf(&b, `<row r="%d">`, n+1)
		for k, c := range ligne {
			if c.Texte == "" && c.Style == Normal {
				continue
			}
			ref := colonne(k) + strconv.Itoa(n+1)
			if c.Nombre {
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
	if liens.Len() > 0 {
		b.WriteString("<hyperlinks>" + liens.String() + "</hyperlinks>")
	}
	b.WriteString("</worksheet>")
	return b.String()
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
	var types, feuilles, rels strings.Builder
	for k, f := range c.feuilles {
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, k+1)
		fmt.Fprintf(&feuilles, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, texte(f.Nom), k+1, k+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, k+1, k+1)
	}
	fichiers := []struct{ nom, contenu string }{
		{"[Content_Types].xml", enTete + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + types.String() + `</Types>`},
		{"_rels/.rels", enTete + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", enTete + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets>` + feuilles.String() + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", enTete + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
			fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`, len(c.feuilles)+1)},
		{"xl/styles.xml", styles},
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
