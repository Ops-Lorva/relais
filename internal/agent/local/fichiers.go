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

// TailleMaxDepot borne un fichier déposé dans echange/.
const TailleMaxDepot = 2 << 30

// errDossierInconnu : seuls echange, depots et captures se lisent.
var errDossierInconnu = errors.New("dossier inconnu")

// cheminDossier rend le chemin du dossier nommé : echange hors de l'état,
// depots (TFTP du jalon 2) et captures dans l'état.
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

// NomAssaini applique à un nom de fichier reçu la règle des dépôts TFTP
// du jalon 2 : dernier élément du chemin, lettres, chiffres, « . », « - »
// et « _ » seulement, sans point en tête, 128 octets au plus, « depot »
// s'il ne reste rien.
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

// nomLisible dit si nom désigne un fichier visible d'un dossier : déjà
// assaini, sans point en tête.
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

// OuvrirFichier ouvre un fichier régulier du dossier, sans suivre de lien.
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
	// Lecture bloquante ordinaire : O_NONBLOCK ne sert qu'à l'ouverture.
	if err := unix.SetNonblock(int(f.Fd()), false); err != nil {
		f.Close()
		return nil, Fichier{}, err
	}
	return f, Fichier{Dossier: dossier, Nom: nom, Taille: st.Size(), Modifie: st.ModTime().Unix()}, nil
}

// DeposerFichier écrit r dans echange/ sous le nom assaini, jamais
// par-dessus un fichier ni à travers un lien (ErrExiste). Un dépôt
// interrompu est gardé à part (.incomplet), jamais supprimé.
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

// mettreDeCote renomme chemin en chemin+suffixe[-n], sans jamais
// remplacer un fichier existant.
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
