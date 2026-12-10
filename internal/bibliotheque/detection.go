package bibliotheque

import (
	"archive/tar"
	"bufio"
	"bytes"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

// teteMax is what is read from the start of a file to guess its type.
const teteMax = 8 << 10

// lireTete returns the start of r, without consuming it: the rest is read
// from the returned reader.
func lireTete(r io.Reader) ([]byte, io.Reader) {
	b := bufio.NewReaderSize(r, teteMax)
	tete, _ := b.Peek(teteMax) // a short file returns less, and an error
	return tete, b
}

// detecterType guesses a file's type by its extension, then by its
// content when the extension is not enough. The returned word goes
// through the same conversion as the type of a fichier.yaml.
func detecterType(nom string, tete []byte) string {
	nom = strings.ToLower(nom)
	ext := path.Ext(nom)
	switch {
	case ext == ".bin" || strings.Contains(nom, ".spa."):
		return typeBibliotheque("image")
	case ext == ".tar":
		if tarIOS(tete) {
			return typeBibliotheque("image")
		}
	case ext == ".cfg" || ext == ".conf":
		return typeBibliotheque("config")
	case ext == ".lic":
		return typeBibliotheque("licence")
	case ext == ".txt" || ext == "":
		if configIOS(tete) {
			return typeBibliotheque("config")
		}
	}
	return typeBibliotheque("")
}

// tarIOS says whether tete starts an IOS image tar archive: its first
// entry is the info file, or carries an image name (…-mz…, …k9…).
func tarIOS(tete []byte) bool {
	h, err := tar.NewReader(bytes.NewReader(tete)).Next()
	if err != nil {
		return false
	}
	n := strings.ToLower(h.Name)
	return n == "info" || strings.Contains(n, "-mz") || strings.Contains(n, "k9")
}

// marqueursIOS are line starts specific to an IOS configuration.
var marqueursIOS = []string{"building configuration", "current configuration", "version ", "hostname ",
	"interface ", "service ", "enable secret", "line vty", "ip route ", "end"}

// configIOS says whether tete is text that looks like an IOS
// configuration: at least three distinct markers at the start of a line.
func configIOS(tete []byte) bool {
	// The start read may cut a character: the last bytes do not count.
	if bytes.IndexByte(tete, 0) >= 0 || !utf8.Valid(tete[:max(0, len(tete)-utf8.UTFMax)]) {
		return false
	}
	vus := map[string]bool{}
	for _, l := range strings.Split(strings.ToLower(string(tete)), "\n") {
		l = strings.TrimSpace(l)
		for _, m := range marqueursIOS {
			if strings.HasPrefix(l, m) && (m != "end" || l == "end") {
				vus[m] = true
			}
		}
	}
	return len(vus) >= 3
}
