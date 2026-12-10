package agentclient

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// EtatLocal is what the box keeps of its pairing, in agent.json.
type EtatLocal struct {
	BoitierID   int64             `json:"boitier_id"`
	Nom         string            `json:"nom"`
	URLAgent    string            `json:"url_agent"` // URL returned at pairing
	Jeton       string            `json:"jeton"`
	CleWGPrivee string            `json:"cle_wg_privee"`
	Ports       map[string]string `json:"ports"` // stable port key → "consoleN"
	// Tunnel is the last tunnel configuration received; nil without a
	// tunnel.
	Tunnel *agentproto.Tunnel `json:"tunnel,omitempty"`
	// URLSecours is the hub's public URL, if the tunnel does not get
	// through; empty for a box paired at milestone 1 (URLAgent stands in for
	// it).
	URLSecours string `json:"url_secours"`
	// HTTPAutorise: paired with --insecure-http (test bench); without it, a
	// hub URL on http:// is never tried, except the tunnel's
	// (URLHubPermise).
	HTTPAutorise bool `json:"http_autorise,omitempty"`
}

// VerrouEtat protects an EtatLocal shared between goroutines (ports,
// tunnel): hold it to modify one of its fields and to write it.
var VerrouEtat sync.Mutex

// LireEtat reads the local state; ok is false if the file does not exist.
func LireEtat(chemin string) (EtatLocal, bool, error) {
	var e EtatLocal
	b, err := LireFichier(chemin)
	if errors.Is(err, fs.ErrNotExist) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	if err := json.Unmarshal(b, &e); err != nil {
		return e, false, fmt.Errorf("agentclient: %s illisible : %w", chemin, err)
	}
	return e, true, nil
}

// EcrireEtat writes the local state in 0600, through a renamed temporary
// file.
func EcrireEtat(chemin string, e EtatLocal) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return EcrireFichier(chemin, append(b, '\n'))
}

// ErrPasUnFichier: a state file is not a regular file.
var ErrPasUnFichier = errors.New("agentclient: pas un fichier régulier")

// OuvrirFichier opens a file of the state folder without following a
// symbolic link or blocking on a pipe, and checks that it is a regular
// file: a link placed instead of a state file is refused.
func OuvrirFichier(chemin string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(chemin, flag|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, perm)
	if errors.Is(err, unix.ELOOP) {
		return nil, fmt.Errorf("%s : %w", chemin, ErrPasUnFichier)
	}
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("%s : %w", chemin, ErrPasUnFichier)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// LireFichier reads a file of the state folder as OuvrirFichier opens it.
func LireFichier(chemin string) ([]byte, error) {
	f, err := OuvrirFichier(chemin, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// creerTemporaire creates a new file next to chemin, never through a link
// (O_EXCL, O_NOFOLLOW).
func creerTemporaire(chemin string) (*os.File, error) {
	for range 100 {
		var r [8]byte
		rand.Read(r[:])
		tmp := filepath.Join(filepath.Dir(chemin), "."+filepath.Base(chemin)+"."+hex.EncodeToString(r[:]))
		f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, errors.New("agentclient: fichier temporaire impossible à créer")
}

// VerifierEcriture says whether the state can be written in dossier: a
// temporary file is created there then removed. To do before what cannot
// be replayed (consuming a pairing code).
func VerifierEcriture(dossier string) error {
	f, err := creerTemporaire(filepath.Join(dossier, "agent.json"))
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// EcrireFichier atomically replaces chemin with b, in 0600. A symbolic
// link in place of chemin is replaced, never followed.
func EcrireFichier(chemin string, b []byte) error {
	f, err := creerTemporaire(chemin)
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, chemin); err != nil {
		return err
	}
	ok = true
	return nil
}

// Revoquer puts the box whose state is cheminEtat back to "not
// provisioned" without deleting anything: agent.json, the lists, the
// settings received from the hub and the client's network profiles
// (profils.json) are renamed to <nom>.revoque-<date>[-n], never over a
// previous rename. A missing file is ignored.
func Revoquer(cheminEtat string, quand time.Time) error {
	dossier := filepath.Dir(cheminEtat)
	suffixe := ".revoque-" + quand.UTC().Format("20060102T150405")
	noms := []string{filepath.Base(cheminEtat), "techniciens.json", "cles_ssh.json", "reglages.json", "profils.json"}
	var erreurs []error
	for _, nom := range noms {
		src := filepath.Join(dossier, nom)
		if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		dst := src + suffixe
		for i := 1; ; i++ {
			if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
				break
			}
			if i == 100 {
				erreurs = append(erreurs, fmt.Errorf("%s : trop de renommages", src))
				dst = ""
				break
			}
			dst = fmt.Sprintf("%s%s-%d", src, suffixe, i)
		}
		if dst == "" {
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			erreurs = append(erreurs, err)
		}
	}
	return errors.Join(erreurs...)
}
