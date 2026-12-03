package etiquette

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"rsc.io/qr"
)

// verifierStructure contrôle en-tête, table xref, trailer et startxref.
func verifierStructure(t *testing.T, b []byte) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) {
		t.Fatalf("en-tête %q", b[:min(len(b), 16)])
	}
	if !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatalf("pas de %s final", "%%EOF")
	}
	m := regexp.MustCompile(`startxref\n(\d+)\n%%EOF\n$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("startxref absent")
	}
	debut, _ := strconv.Atoi(string(m[1]))
	if !bytes.HasPrefix(b[debut:], []byte("xref\n0 ")) {
		t.Fatalf("startxref %d ne vise pas xref", debut)
	}
	var n int
	lignes := strings.Split(string(b[debut:]), "\n")
	if _, err := fmtSscan(lignes[1], &n); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < n; i++ {
		e := lignes[2+i]
		if len(e) != 19 || !strings.HasSuffix(e, " 00000 n ") {
			t.Fatalf("entrée xref %d : %q", i, e)
		}
		off, _ := strconv.Atoi(e[:10])
		if !bytes.HasPrefix(b[off:], []byte(strconv.Itoa(i)+" 0 obj\n")) {
			t.Fatalf("objet %d attendu à %d : %q", i, off, b[off:min(len(b), off+12)])
		}
	}
	trailer := string(b[debut:])
	if !strings.Contains(trailer, "trailer\n<< /Size "+strconv.Itoa(n)+" /Root 1 0 R >>") {
		t.Fatalf("trailer : %s", trailer)
	}
}

func fmtSscan(s string, n *int) (int, error) {
	c := strings.Fields(s)
	v, err := strconv.Atoi(c[1])
	*n = v
	return 1, err
}

func TestPDFValide(t *testing.T) {
	for _, format := range []string{"62x100", "a4"} {
		for _, langue := range []string{"fr", "en", "es"} {
			b, err := PDF(exemple(), format, langue)
			if err != nil {
				t.Fatal(err)
			}
			verifierStructure(t, b)
			if format == "a4" && !strings.Contains(string(b), "/MediaBox [0 0 595.28 841.89]") {
				t.Fatal("A4 attendu")
			}
			if format == "62x100" && !strings.Contains(string(b), "/MediaBox [0 0 175.75 283.46]") {
				t.Fatal("62 × 100 mm attendu")
			}
			if langue != "es" {
				continue
			}
			texte := pdftotext(t, b)
			for _, s := range []string{"relais-04", "Relais-04", "x7Kp-29qa-Lm3e", "http://10.42.0.1", "0123456789ABCDEF", "Contraseña"} {
				if !strings.Contains(texte, s) {
					t.Fatalf("%s %s : %q absent de\n%s", format, langue, s, texte)
				}
			}
		}
	}
}

// pdftotext rend le texte lu par pdftotext, ou saute le test.
func pdftotext(t *testing.T, b []byte) string {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext absent")
	}
	f := filepath.Join(t.TempDir(), "e.pdf")
	if err := os.WriteFile(f, b, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", "-enc", "UTF-8", f, "-").CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("Syntax Error")) {
		t.Fatalf("pdftotext : %v\n%s", err, out)
	}
	return string(out)
}

func TestCaracteresHorsASCII(t *testing.T) {
	e := exemple()
	e.SSID = "Café‑Relais (1)"
	e.Nom = `relais\04`
	b, err := PDF(e, "62x100", "fr")
	if err != nil {
		t.Fatal(err)
	}
	verifierStructure(t, b)
	texte := pdftotext(t, b)
	if !strings.Contains(texte, "Café-Relais (1)") || !strings.Contains(texte, `relais\04`) {
		t.Fatalf("%s", texte)
	}
}

var rectangle = regexp.MustCompile(`(?m)^([\d.]+) ([\d.]+) ([\d.]+) ([\d.]+) re$`)

func TestQRDecodable(t *testing.T) {
	e := exemple()
	e.MotDePasse = `p;a:s\s`
	b, err := PDF(e, "62x100", "fr")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i, j := strings.Index(s, "%qr\n"), strings.Index(s, "%fin-qr\n")
	if i < 0 || j < i {
		t.Fatal("QR absent")
	}
	type module struct{ x, y float64 }
	var modules []module
	taille := 0.0
	for _, m := range rectangle.FindAllStringSubmatch(s[i:j], -1) {
		x, _ := strconv.ParseFloat(m[1], 64)
		y, _ := strconv.ParseFloat(m[2], 64)
		taille, _ = strconv.ParseFloat(m[3], 64)
		modules = append(modules, module{x, y})
	}
	attendu, err := qr.Encode(TexteQRWifi(e.SSID, e.MotDePasse), qr.M)
	if err != nil {
		t.Fatal(err)
	}
	// Le module en haut à gauche (motif de repérage) est le premier noir.
	x0, haut := math.Inf(1), math.Inf(-1)
	for _, m := range modules {
		x0, haut = math.Min(x0, m.x), math.Max(haut, m.y)
	}
	noirs := map[[2]int]bool{}
	for _, m := range modules {
		noirs[[2]int{int(math.Round((m.x - x0) / taille)), int(math.Round((haut - m.y) / taille))}] = true
	}
	n := 0
	for y := 0; y < attendu.Size; y++ {
		for x := 0; x < attendu.Size; x++ {
			if attendu.Black(x, y) {
				n++
			}
			if attendu.Black(x, y) != noirs[[2]int{x, y}] {
				t.Fatalf("module (%d, %d) différent", x, y)
			}
		}
	}
	if n != len(noirs) {
		t.Fatalf("%d modules dessinés, %d attendus", len(noirs), n)
	}
}
