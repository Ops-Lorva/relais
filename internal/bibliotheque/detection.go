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

// teteMax est ce qu'on lit du début d'un fichier pour en deviner le type.
const teteMax = 8 << 10

// lireTete rend le début de r, sans le consommer : la suite se lit sur le
// lecteur rendu.
func lireTete(r io.Reader) ([]byte, io.Reader) {
	b := bufio.NewReaderSize(r, teteMax)
	tete, _ := b.Peek(teteMax) // un fichier court rend moins, et une erreur
	return tete, b
}

// detecterType devine le type d'un fichier par son extension, puis par son
// contenu quand l'extension ne suffit pas. Le mot rendu passe par la même
// conversion que le type d'un fichier.yaml.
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

// tarIOS dit si tete commence une archive tar d'image IOS : sa première
// entrée est le fichier info, ou porte un nom d'image (…-mz…, …k9…).
func tarIOS(tete []byte) bool {
	h, err := tar.NewReader(bytes.NewReader(tete)).Next()
	if err != nil {
		return false
	}
	n := strings.ToLower(h.Name)
	return n == "info" || strings.Contains(n, "-mz") || strings.Contains(n, "k9")
}

// marqueursIOS sont des débuts de ligne propres à une configuration IOS.
var marqueursIOS = []string{"building configuration", "current configuration", "version ", "hostname ",
	"interface ", "service ", "enable secret", "line vty", "ip route ", "end"}

// configIOS dit si tete est du texte qui ressemble à une configuration
// IOS : au moins trois marqueurs distincts en début de ligne.
func configIOS(tete []byte) bool {
	// Le début lu peut couper un caractère : les derniers octets ne comptent pas.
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
