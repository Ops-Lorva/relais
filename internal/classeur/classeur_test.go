package classeur

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestClasseur(t *testing.T) {
	c := Nouveau()
	vue := c.Feuille("Vue d'ensemble", 30, 12)
	baie := c.Feuille("Baie IDF-10 / [local]: très long nom de baie qui déborde")
	autre := c.Feuille(strings.ToUpper(baie.Nom))
	if baie.Nom != "Baie IDF-10    local   très lon" || len([]rune(autre.Nom)) > 31 || !strings.HasSuffix(autre.Nom, "(2)") {
		t.Errorf("noms : %q, %q", baie.Nom, autre.Nom)
	}
	vue.Textes(Titre, "Clinique <Nord> & Cie")
	vue.Vide()
	vue.Ligne(Cellule{Texte: baie.Nom, Style: Lien, Vers: baie.Nom}, N(24))
	baie.Textes(Entete, "U", "Équipement")
	baie.Ligne(N(14), T("SW-01\x01 «é»"))
	var b bytes.Buffer
	if err := c.Ecrire(&b); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	lu := map[string]string{}
	for _, f := range z.File {
		r, _ := f.Open()
		x, _ := io.ReadAll(r)
		r.Close()
		lu[f.Name] = string(x)
		// Chaque partie est du XML bien formé.
		d := xml.NewDecoder(bytes.NewReader(x))
		for {
			if _, err := d.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s : %v", f.Name, err)
			}
		}
	}
	for nom, morceaux := range map[string][]string{
		"xl/workbook.xml":          {`<sheet name="Vue d&#39;ensemble" sheetId="1" r:id="rId1"/>`, `sheetId="3"`},
		"xl/worksheets/sheet1.xml": {`<col min="1" max="1" width="30" customWidth="1"/>`, `Clinique &lt;Nord&gt; &amp; Cie`, `<c r="B3" s="0"><v>24</v></c>`, `<hyperlink ref="A3" location="&#39;Baie IDF-10    local   très lon&#39;!A1"`},
		"xl/worksheets/sheet2.xml": {`<c r="A1" s="1" t="inlineStr">`, `SW-01 «é»`},
		"[Content_Types].xml":      {`/xl/worksheets/sheet3.xml`},
	} {
		for _, m := range morceaux {
			if !strings.Contains(lu[nom], m) {
				t.Errorf("%s sans %q", nom, m)
			}
		}
	}
}

func TestColonne(t *testing.T) {
	for k, v := range map[int]string{0: "A", 25: "Z", 26: "AA", 27: "AB", 701: "ZZ", 702: "AAA"} {
		if colonne(k) != v {
			t.Errorf("colonne(%d) = %s", k, colonne(k))
		}
	}
}
