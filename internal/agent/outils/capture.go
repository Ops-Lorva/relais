package outils

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

// Limites d'une capture.
const (
	DureeMaxCapture  = 15 * time.Minute
	TailleMaxCapture = 200 << 20 // octets
	longueurFiltre   = 1024
	// placeMinimale : en pourcentage de la partition de l'état.
	placeMinimale = 10
)

// DossierCaptures est relatif au dossier d'état de l'agent.
const DossierCaptures = "captures"

// Capturer lance dumpcap sur une interface du boîtier, filtre vérifié au
// préalable, durée et taille bornées.
func (o *lanceur) Capturer(ctx context.Context, c Capture) (string, error) {
	if err := o.verifierInterface(c.Interface); err != nil {
		return "", err
	}
	if c.Duree < 0 || c.Duree > DureeMaxCapture {
		return "", invalide("durée %v (15 min au plus)", c.Duree)
	}
	if c.TailleMax < 0 || c.TailleMax > TailleMaxCapture {
		return "", invalide("taille %d (200 Mio au plus)", c.TailleMax)
	}
	if len(c.Filtre) > longueurFiltre || strings.IndexFunc(c.Filtre, unicode.IsControl) >= 0 {
		return "", invalide("filtre")
	}
	duree, taille := c.Duree, c.TailleMax
	if duree == 0 {
		duree = DureeMaxCapture
	}
	if taille == 0 {
		taille = TailleMaxCapture
	}
	// Secondes et Kio entiers, au moins 1.
	secondes := max(int64((duree+time.Second-1)/time.Second), 1)
	kio := max((taille+1023)/1024, 1)

	if err := o.reserver(&o.capture); err != nil {
		return "", err
	}
	id, err := o.capturer(ctx, c.Interface, c.Filtre, secondes, kio)
	if err != nil {
		o.liberer(&o.capture)
	}
	return id, err
}

func (o *lanceur) capturer(ctx context.Context, iface, filtre string, secondes, kio int64) (string, error) {
	if filtre != "" {
		// dumpcap -d rend le code BPF du filtre, sans rien capturer. Sur un
		// filtre invalide, dumpcap 4.4 sort en 0 sans rien écrire : seul le
		// code compte.
		code, err := o.x.Lancer(ctx, "dumpcap", "-i", iface, "-f", filtre, "-d")
		if err != nil {
			return "", invalide("filtre : %v", err)
		}
		if !strings.Contains(string(code), "(000)") {
			return "", invalide("filtre %q non compilé par dumpcap", filtre)
		}
	}
	dossier := filepath.Join(o.dossier, DossierCaptures)
	if err := os.MkdirAll(dossier, 0o750); err != nil {
		return "", err
	}
	libre, total, err := o.placeLibre(dossier)
	if err != nil {
		return "", err
	}
	if total == 0 || libre*100 < total*placeMinimale {
		return "", ErrPlace
	}
	nom, err := nomLibre(dossier, o.maintenant().Format("20060102-150405")+"-"+iface, ".pcapng")
	if err != nil {
		return "", err
	}
	chemin := filepath.Join(dossier, nom)
	args := []string{"-q", "-i", iface}
	if filtre != "" {
		args = append(args, "-f", filtre)
	}
	args = append(args, "-a", fmt.Sprintf("duration:%d", secondes), "-a", fmt.Sprintf("filesize:%d", kio), "-w", chemin)

	t := o.nouvelleTache("capture")
	t.mu.Lock()
	t.r.Fichier = nom
	t.mu.Unlock()
	fin := func(err error) {
		o.liberer(&o.capture)
		t.finir(o.maintenant(), err, nil)
	}
	if err := o.lancer(ctx, t, nil, fin, "dumpcap", args...); err != nil {
		o.oublier(t)
		return "", err
	}
	o.occuper(&o.capture, t.r.ID)
	return t.r.ID, nil
}

// nomLibre rend base+ext, ou base-2+ext, base-3+ext… : un nom encore
// libre dans dossier, pour ne jamais écraser un fichier existant (une
// seule capture à la fois, donc pas de course entre deux).
func nomLibre(dossier, base, ext string) (string, error) {
	for i := 1; i < 1000; i++ {
		nom := base + ext
		if i > 1 {
			nom = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		_, err := os.Lstat(filepath.Join(dossier, nom))
		if errors.Is(err, os.ErrNotExist) {
			return nom, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("outils : trop de fichiers %s%s", base, ext)
}

// verifierInterface n'accepte qu'une interface du système, hors lo et
// relais0.
func (o *lanceur) verifierInterface(nom string) error {
	if interfacesExclues[nom] {
		return invalide("interface %q", nom)
	}
	l, err := o.interfaces()
	if err != nil {
		return err
	}
	for _, i := range l {
		if i == nom {
			return nil
		}
	}
	return invalide("interface %q", nom)
}

// Interfaces rend les interfaces proposées à la capture.
func Interfaces() []string {
	l, _ := interfacesSysteme()
	var r []string
	for _, i := range l {
		if !interfacesExclues[i] {
			r = append(r, i)
		}
	}
	return r
}

func interfacesSysteme() ([]string, error) {
	l, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	noms := make([]string, 0, len(l))
	for _, i := range l {
		noms = append(noms, i.Name)
	}
	return noms, nil
}

// placeLibre rend la place disponible et la taille de la partition.
func placeLibre(chemin string) (uint64, uint64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(chemin, &s); err != nil {
		return 0, 0, err
	}
	return s.Bavail * uint64(s.Bsize), s.Blocks * uint64(s.Bsize), nil
}

// capturesSurDisque liste les captures gardées, de la plus récente à la
// plus ancienne.
func capturesSurDisque(dossier string) []Resultat {
	entrees, _ := os.ReadDir(filepath.Join(dossier, DossierCaptures))
	var l []Resultat
	for _, e := range entrees {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pcapng") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		l = append(l, Resultat{ID: DossierCaptures + "/" + e.Name(), Type: "capture", Fichier: e.Name(),
			Debut: info.ModTime().Unix(), Fin: info.ModTime().Unix()})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Fichier > l[j].Fichier })
	return l
}
