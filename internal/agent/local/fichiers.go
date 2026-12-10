package local

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// TailleMaxDepot bounds a file dropped into echange/.
const TailleMaxDepot = 2 << 30

// errDossierInconnu: only echange, depots and captures can be read.
var errDossierInconnu = errors.New("dossier inconnu")

// cheminDossier returns the path of the named folder: echange outside
// the state, depots (milestone 2 TFTP) and captures in the state.
func (s *service) cheminDossier(dossier string) (string, error) {
	switch dossier {
	case "echange":
		return s.c.Echange, nil
	case "depots":
		return filepath.Join(s.c.Dossier, agent.DossierDepots), nil
	case "captures":
		return filepath.Join(s.c.Dossier, "captures"), nil
	}
	return "", errDossierInconnu
}

// NomAssaini applies to a received file name the milestone 2 TFTP drop
// rule: last element of the path, letters, digits, ".", "-" and "_"
// only, no leading dot, 128 bytes at most, "depot" if nothing is left.
func NomAssaini(demande string) string {
	demande = strings.ReplaceAll(demande, `\`, "/")
	if i := strings.LastIndexByte(demande, '/'); i >= 0 {
		demande = demande[i+1:]
	}
	nom := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, demande)
	nom = strings.TrimLeft(nom, ".")
	if len(nom) > 128 {
		nom = nom[:128]
	}
	if nom == "" {
		nom = "depot"
	}
	return nom
}

// nomLisible says whether nom designates a visible file of a folder:
// already sanitised, no leading dot.
func nomLisible(nom string) bool { return nom != "" && NomAssaini(nom) == nom }

func (s *service) Fichiers(dossier string) ([]Fichier, error) {
	d, err := s.cheminDossier(dossier)
	if err != nil {
		return nil, err
	}
	entrees, err := os.ReadDir(d)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []Fichier
	for _, e := range entrees {
		if !e.Type().IsRegular() || !nomLisible(e.Name()) || strings.HasSuffix(e.Name(), ".incomplet") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		l = append(l, Fichier{Dossier: dossier, Nom: e.Name(), Taille: info.Size(), Modifie: info.ModTime().Unix()})
	}
	slices.SortFunc(l, func(a, b Fichier) int { return strings.Compare(a.Nom, b.Nom) })
	return l, nil
}

// OuvrirFichier opens a regular file of the folder, without following a
// link.
func (s *service) OuvrirFichier(dossier, nom string) (io.ReadCloser, Fichier, error) {
	d, err := s.cheminDossier(dossier)
	if err != nil {
		return nil, Fichier{}, err
	}
	if !nomLisible(nom) {
		return nil, Fichier{}, fs.ErrNotExist
	}
	f, err := agentclient.OuvrirFichier(filepath.Join(d, nom), os.O_RDONLY, 0)
	if err != nil {
		return nil, Fichier{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, Fichier{}, err
	}
	// Ordinary blocking read: O_NONBLOCK only serves for the opening.
	if err := unix.SetNonblock(int(f.Fd()), false); err != nil {
		f.Close()
		return nil, Fichier{}, err
	}
	return f, Fichier{Dossier: dossier, Nom: nom, Taille: st.Size(), Modifie: st.ModTime().Unix()}, nil
}

// DeposerFichier writes r into echange/ under the sanitised name, never
// over a file nor through a link (ErrExiste). An interrupted drop is
// kept aside (.incomplet), never deleted.
func (s *service) DeposerFichier(id Identite, nom string, r io.Reader) (Fichier, error) {
	nom = NomAssaini(nom)
	chemin := filepath.Join(s.c.Echange, nom)
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o660)
	if errors.Is(err, fs.ErrExist) {
		return Fichier{}, ErrExiste
	}
	if err != nil {
		return Fichier{}, err
	}
	n, err := io.Copy(f, io.LimitReader(r, TailleMaxDepot+1))
	if err == nil && n > TailleMaxDepot {
		err = fmt.Errorf("fichier de plus de %d Gio", TailleMaxDepot>>30)
	}
	if err == nil {
		err = f.Sync()
	}
	if errF := f.Close(); err == nil {
		err = errF
	}
	if err != nil {
		mettreDeCote(chemin, ".incomplet")
		return Fichier{}, err
	}
	s.Journal(id, "fichier.depot", nom)
	st, err := os.Lstat(chemin)
	if err != nil {
		return Fichier{}, err
	}
	return Fichier{Dossier: "echange", Nom: nom, Taille: n, Modifie: st.ModTime().Unix()}, nil
}

// mettreDeCote renames chemin to chemin+suffixe[-n], never replacing an
// existing file.
func mettreDeCote(chemin, suffixe string) error {
	dst := chemin + suffixe
	for i := 1; i < 100; i++ {
		if err := unix.Renameat2(unix.AT_FDCWD, chemin, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE); !errors.Is(err, unix.EEXIST) {
			return err
		}
		dst = fmt.Sprintf("%s%s-%d", chemin, suffixe, i)
	}
	return fs.ErrExist
}
