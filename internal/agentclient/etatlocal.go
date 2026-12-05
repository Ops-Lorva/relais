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

// EtatLocal est ce que le boîtier garde de son appairage, dans agent.json.
type EtatLocal struct {
	BoitierID   int64             `json:"boitier_id"`
	Nom         string            `json:"nom"`
	URLAgent    string            `json:"url_agent"` // URL rendue à l'appairage
	Jeton       string            `json:"jeton"`
	CleWGPrivee string            `json:"cle_wg_privee"`
	Ports       map[string]string `json:"ports"` // clé stable du port → "consoleN"
	// Tunnel est la dernière configuration de tunnel reçue ; nil sans tunnel.
	Tunnel *agentproto.Tunnel `json:"tunnel,omitempty"`
	// URLSecours est l'URL publique du hub, si le tunnel ne passe pas ;
	// vide pour un boîtier appairé au jalon 1 (URLAgent en tient lieu).
	URLSecours string `json:"url_secours"`
	// HTTPAutorise : appairé avec --insecure-http (banc d'essai) ; sans
	// lui, une URL du hub en http:// n'est jamais essayée, sauf celle du
	// tunnel (URLHubPermise).
	HTTPAutorise bool `json:"http_autorise,omitempty"`
}

// VerrouEtat protège un EtatLocal partagé entre goroutines (ports,
// tunnel) : le tenir pour en modifier un champ et pour l'écrire.
var VerrouEtat sync.Mutex

// LireEtat lit l'état local ; ok est faux si le fichier n'existe pas.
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

// EcrireEtat écrit l'état local en 0600, par un fichier temporaire renommé.
func EcrireEtat(chemin string, e EtatLocal) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return EcrireFichier(chemin, append(b, '\n'))
}

// ErrPasUnFichier : un fichier d'état n'est pas un fichier régulier.
var ErrPasUnFichier = errors.New("agentclient: pas un fichier régulier")

// OuvrirFichier ouvre un fichier du dossier d'état sans suivre de lien
// symbolique ni bloquer sur un tube, et vérifie que c'est un fichier
// régulier : un lien posé à la place d'un fichier d'état est refusé.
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

// LireFichier lit un fichier du dossier d'état comme OuvrirFichier l'ouvre.
func LireFichier(chemin string) ([]byte, error) {
	f, err := OuvrirFichier(chemin, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// creerTemporaire crée un fichier neuf à côté de chemin, jamais à travers
// un lien (O_EXCL, O_NOFOLLOW).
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

// VerifierEcriture dit si l'état peut s'écrire dans dossier : un fichier
// temporaire y est créé puis retiré. À faire avant ce qui ne se rejoue
// pas (consommer un code d'appairage).
func VerifierEcriture(dossier string) error {
	f, err := creerTemporaire(filepath.Join(dossier, "agent.json"))
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// EcrireFichier remplace chemin par b de façon atomique, en 0600. Un lien
// symbolique à la place de chemin est remplacé, jamais suivi.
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

// Revoquer remet le boîtier dont l'état est cheminEtat en « non
// provisionné » sans rien supprimer : agent.json, les listes, les
// réglages reçus du hub et les profils réseau du client (profils.json)
// sont renommés en <nom>.revoque-<date>[-n], jamais par-dessus un
// renommage précédent. Un fichier absent est ignoré.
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
