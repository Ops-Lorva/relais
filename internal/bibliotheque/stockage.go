package bibliotheque

import (
	"crypto/md5"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Folders of RELAIS_DATA_DIR: uploads are written into tmp/ then renamed
// into bibliotheque/; nothing goes through /tmp.
const (
	dossierTmp  = "tmp"
	dossierBib  = "bibliotheque"
	extensionFi = ".rlv"
)

var errTropGros = errors.New("bibliotheque: fichier trop gros")

// errLecture wraps a read error of the source (upload cut).
type errLecture struct{ err error }

func (e errLecture) Error() string { return "bibliotheque: lecture de l'envoi : " + e.err.Error() }
func (e errLecture) Unwrap() error { return e.err }

// lecteurErreur distinguishes the source's errors from the write's.
type lecteurErreur struct{ r io.Reader }

func (l lecteurErreur) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if err != nil && err != io.EOF {
		err = errLecture{err}
	}
	return n, err
}

// temporaire is an encrypted upload being written into tmp/.
type temporaire struct {
	d      *app.Deps
	f      *os.File
	taille int64
	sha512 string
	md5    string
}

// ecrireTemporaire encrypts r into a file of tmp/ computing the hashes of
// the plaintext; beyond max bytes, errTropGros. On error, the temporary
// file is already abandoned.
func ecrireTemporaire(d *app.Deps, r io.Reader, max int64) (*temporaire, error) {
	dir := filepath.Join(d.Cfg.Donnees, dossierTmp)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "envoi-")
	if err != nil {
		return nil, err
	}
	t := &temporaire{d: d, f: f}
	if err := t.remplir(r, max); err != nil {
		t.abandonner()
		return nil, err
	}
	return t, nil
}

func (t *temporaire) remplir(r io.Reader, max int64) error {
	chiffre, err := t.d.Cles.Ecrivain(t.f)
	if err != nil {
		return err
	}
	h512, h5 := sha512.New(), md5.New()
	n, err := io.Copy(io.MultiWriter(chiffre, h512, h5), lecteurErreur{io.LimitReader(r, max+1)})
	if err != nil {
		return err
	}
	if n > max {
		return errTropGros
	}
	if err := chiffre.Close(); err != nil {
		return err
	}
	if err := t.f.Sync(); err != nil {
		return err
	}
	if err := t.f.Close(); err != nil {
		return err
	}
	t.taille, t.sha512, t.md5 = n, hex.EncodeToString(h512.Sum(nil)), hex.EncodeToString(h5.Sum(nil))
	return nil
}

// installer renames the temporary file to its final path, relative to
// RELAIS_DATA_DIR.
func (t *temporaire) installer(chemin string) error {
	dest := filepath.Join(t.d.Cfg.Donnees, chemin)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return os.Rename(t.f.Name(), dest)
}

// abandonner sets the temporary file aside under
// tmp/abandon-<horodatage>-…: nothing is deleted.
func (t *temporaire) abandonner() {
	t.f.Close()
	abandonner(t.d, t.f.Name())
}

// abandonner renames the file to tmp/abandon-<horodatage>-<nom>.
func abandonner(d *app.Deps, chemin string) {
	dest := filepath.Join(d.Cfg.Donnees, dossierTmp,
		fmt.Sprintf("abandon-%s-%s", time.Now().UTC().Format("20060102T150405.000000000"), filepath.Base(chemin)))
	if err := os.Rename(chemin, dest); err != nil {
		log.Printf("bibliotheque: abandon de %s : %v", chemin, err)
	}
}

// cheminFichier returns the path, relative to RELAIS_DATA_DIR, of file id.
func cheminFichier(id int64) string {
	return filepath.Join(dossierBib, fmt.Sprintf("%d%s", id, extensionFi))
}

// Stockage is the occupancy of the disk that carries RELAIS_DATA_DIR.
type Stockage struct {
	Utilise, Total int64
	Pourcent       int
}

func stockage(d *app.Deps) (Stockage, bool) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(d.Cfg.Donnees, &s); err != nil || s.Blocks == 0 {
		return Stockage{}, false
	}
	total := int64(s.Blocks) * int64(s.Bsize)
	utilise := total - int64(s.Bfree)*int64(s.Bsize)
	return Stockage{Utilise: utilise, Total: total, Pourcent: int(utilise * 100 / total)}, true
}
