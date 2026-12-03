package etiquette

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"rsc.io/qr"
)

// Dimensions en points PDF (1/72 de pouce).
const (
	mm             = 72 / 25.4
	largeurEtiq    = 62 * mm
	hauteurEtiq    = 100 * mm
	largeurA4      = 210 * mm
	hauteurA4      = 297 * mm
	marge          = 10.0
	coteQR         = 112.0
	longueurRepere = 14.0
	ecartRepere    = 4.0
)

// Formats rend les formats de l'étiquette : la bande de 62 × 100 mm des
// imprimantes d'étiquettes, ou une feuille A4 avec repères de coupe.
func Formats() []string { return []string{"62x100", "a4"} }

// Polices de base du PDF : aucune n'est embarquée.
const (
	helvetica     = "/F1"
	helveticaGras = "/F2"
	courier       = "/F3"
)

// PDF rend l'étiquette en PDF 1.4.
func PDF(e Etiquette, format, langue string) ([]byte, error) {
	tx, ok := textes[langue]
	if !ok {
		return nil, fmt.Errorf("etiquette : langue %q (fr, en, es)", langue)
	}
	code, err := qr.Encode(TexteQRWifi(e.SSID, e.MotDePasse), qr.M)
	if err != nil {
		return nil, fmt.Errorf("etiquette : QR : %w", err)
	}
	var p page
	switch format {
	case "62x100":
		p = page{largeur: largeurEtiq, hauteur: hauteurEtiq}
		p.dessiner(0, 0, e, tx, code)
	case "a4":
		p = page{largeur: largeurA4, hauteur: hauteurA4}
		ox, oy := (largeurA4-largeurEtiq)/2, (hauteurA4-hauteurEtiq)/2
		p.reperes(ox, oy, largeurEtiq, hauteurEtiq)
		p.dessiner(ox, oy, e, tx, code)
	default:
		return nil, fmt.Errorf("etiquette : format %q (62x100, a4)", format)
	}
	return p.pdf(), nil
}

// page est une page en cours de dessin.
type page struct {
	largeur, hauteur float64
	contenu          bytes.Buffer
}

// dessiner place l'étiquette, coin bas gauche en (ox, oy).
func (p *page) dessiner(ox, oy float64, e Etiquette, tx textesEtiquette, code *qr.Code) {
	l := largeurEtiq - 2*marge
	x := ox + marge
	y := oy + hauteurEtiq - marge

	y -= 14
	p.texte(helveticaGras, ajuster(e.Nom, helveticaGras, 14, l), x, y, e.Nom)
	y -= 12
	p.texte(helvetica, 7, x, y, tx.wifi)
	y -= 12
	p.texte(helvetica, ajuster(e.SSID, helvetica, 11, l), x, y, e.SSID)
	y -= 11
	p.texte(helvetica, 7, x, y, tx.motDePasse)
	y -= 12
	p.texte(courier, ajuster(e.MotDePasse, courier, 11, l), x, y, e.MotDePasse)

	// QR : un rectangle par module noir, sans zone de silence dessinée
	// (la marge blanche autour en tient lieu, quatre modules environ).
	y -= 13
	module := coteQR / float64(code.Size)
	qx := ox + (largeurEtiq-coteQR)/2
	p.contenu.WriteString("%qr\n")
	for j := 0; j < code.Size; j++ {
		for i := 0; i < code.Size; i++ {
			if code.Black(i, j) {
				fmt.Fprintf(&p.contenu, "%s %s %s %s re\n", nombre(qx+float64(i)*module), nombre(y-float64(j+1)*module), nombre(module), nombre(module))
			}
		}
	}
	p.contenu.WriteString("f\n%fin-qr\n")
	y -= coteQR + 13
	taille := ajuster(tx.scanner, helvetica, 6.5, l)
	p.texte(helvetica, taille, ox+(largeurEtiq-largeur(tx.scanner, helvetica)*taille)/2, y, tx.scanner)

	y -= 12
	p.texte(helvetica, 7, x, y, tx.page)
	y -= 11
	p.texte(helvetica, ajuster(e.Adresse, helvetica, 10, l), x, y, e.Adresse)

	if e.Empreinte == "" {
		return
	}
	y -= 13
	p.texte(helvetica, ajuster(tx.empreinte, helvetica, 6.5, l), x, y, tx.empreinte)
	g := strings.Fields(e.Empreinte)
	for i := 0; i < len(g); i += 2 {
		ligne := strings.Join(g[i:min(i+2, len(g))], " ")
		y -= 9
		p.texte(courier, ajuster(ligne, courier, 7.5, l), x, y, ligne)
	}
}

// reperes trace les repères de coupe aux quatre coins du rectangle.
func (p *page) reperes(x, y, l, h float64) {
	p.contenu.WriteString("0.5 w\n")
	for _, c := range [][2]float64{{x, y}, {x + l, y}, {x, y + h}, {x + l, y + h}} {
		dx, dy := 1.0, 1.0
		if c[0] == x {
			dx = -1
		}
		if c[1] == y {
			dy = -1
		}
		p.trait(c[0]+dx*ecartRepere, c[1], c[0]+dx*(ecartRepere+longueurRepere), c[1])
		p.trait(c[0], c[1]+dy*ecartRepere, c[0], c[1]+dy*(ecartRepere+longueurRepere))
	}
}

func (p *page) trait(x1, y1, x2, y2 float64) {
	fmt.Fprintf(&p.contenu, "%s %s m %s %s l S\n", nombre(x1), nombre(y1), nombre(x2), nombre(y2))
}

func (p *page) texte(police string, taille, x, y float64, s string) {
	fmt.Fprintf(&p.contenu, "BT %s %s Tf 1 0 0 1 %s %s Tm (%s) Tj ET\n", police, nombre(taille), nombre(x), nombre(y), chainePDF(s))
}

// pdf écrit le document : catalogue, pages, page, contenu, trois polices
// de base, puis la table xref et le trailer.
func (p *page) pdf() []byte {
	police := func(nom string) string {
		return "<< /Type /Font /Subtype /Type1 /BaseFont /" + nom + " /Encoding /WinAnsiEncoding >>"
	}
	objets := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 " + nombre(p.largeur) + " " + nombre(p.hauteur) + "]" +
			" /Resources << /Font << /F1 5 0 R /F2 6 0 R /F3 7 0 R >> >> /Contents 4 0 R >>",
		"<< /Length " + strconv.Itoa(p.contenu.Len()) + " >>\nstream\n" + p.contenu.String() + "endstream",
		police("Helvetica"),
		police("Helvetica-Bold"),
		police("Courier"),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	positions := make([]int, len(objets))
	for i, o := range objets {
		positions[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objets)+1)
	for _, pos := range positions {
		fmt.Fprintf(&b, "%010d 00000 n \n", pos)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objets)+1, xref)
	return b.Bytes()
}

// nombre écrit un nombre avec deux décimales au plus.
func nombre(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

// chainePDF code s en WinAnsi et l'échappe pour une chaîne PDF ( … ).
func chainePDF(s string) string {
	var b strings.Builder
	for _, c := range winAnsi(s) {
		if c == '(' || c == ')' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// Caractères WinAnsi hors de Latin-1.
var cp1252 = map[rune]byte{
	'€': 0x80, '‚': 0x82, '„': 0x84, '…': 0x85, '‘': 0x91, '’': 0x92,
	'“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'‐': '-', '‑': '-', ' ': 0xa0,
}

// winAnsi code s pour les polices de base ; un caractère sans équivalent
// devient « ? ».
func winAnsi(s string) []byte {
	var b []byte
	for _, r := range s {
		switch {
		case r >= 0x20 && r < 0x7f, r >= 0xa0 && r <= 0xff:
			b = append(b, byte(r))
		case cp1252[r] != 0:
			b = append(b, cp1252[r])
		default:
			b = append(b, '?')
		}
	}
	return b
}

// Chasses de Helvetica (millièmes de corps), de l'espace au tilde.
var chasseHelvetica = [95]int{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

// largeur rend la largeur de s pour un corps de 1 point.
func largeur(s, police string) float64 {
	total := 0
	for _, c := range winAnsi(s) {
		switch {
		case police == courier:
			total += 600
		case c >= 0x20 && c < 0x7f:
			total += chasseHelvetica[c-0x20]
		default:
			total += 556
		}
	}
	l := float64(total) / 1000
	if police == helveticaGras {
		l *= 1.08 // le gras est un peu plus large
	}
	return l
}

// ajuster rend le corps le plus grand, au plus taille, qui fait tenir s
// dans l points (4 points au moins).
func ajuster(s, police string, taille, l float64) float64 {
	if w := largeur(s, police); w > 0 && w*taille > l {
		taille = max(l/w, 4)
	}
	return taille
}
