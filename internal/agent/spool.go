package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Fichiers de la file d'événements, dans le dossier d'état.
const (
	fichierFile     = "evenements.jsonl"
	fichierPosition = "evenements.pos"
	fichierVerrou   = "evenements.lock"
	// tailleRotation : une file entièrement envoyée qui dépasse cette
	// taille est renommée evenements-<date>.jsonl.
	tailleRotation = 1 << 20
)

// Spool est la file des événements à remonter au hub (mode technicien),
// gardée sur disque tant que le hub est injoignable : evenements.jsonl en
// ajout seul, evenements.pos pour ce qui est déjà parti. Plusieurs
// processus peuvent y écrire (service, relais-agent technicien).
type Spool struct {
	dossier string
	mu      sync.Mutex // un seul Vider à la fois dans le processus
}

// OuvrirSpool rend la file du dossier d'état.
func OuvrirSpool(dossier string) (*Spool, error) {
	st, err := os.Stat(dossier)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("file d'événements : %s n'est pas un dossier", dossier)
	}
	return &Spool{dossier: dossier}, nil
}

func (s *Spool) chemin(nom string) string { return filepath.Join(s.dossier, nom) }

// verrouiller prend le verrou inter-processus de la file.
func (s *Spool) verrouiller() (func(), error) {
	return verrouFichier(s.dossier, fichierVerrou)
}

// Ajouter écrit m à la fin de la file.
func (s *Spool) Ajouter(m agentproto.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	liberer, err := s.verrouiller()
	if err != nil {
		return err
	}
	defer liberer()
	chemin := s.chemin(fichierFile)
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return proprietaire(s.dossier, chemin)
}

// Vider envoie dans l'ordre les événements pas encore partis et avance la
// position après chaque envoi réussi. Il s'arrête à la première erreur
// d'envoi, qu'il rend : le reste repartira au prochain appel.
func (s *Spool) Vider(envoyer func(agentproto.Message) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	liberer, err := s.verrouiller()
	if err != nil {
		return err
	}
	pos, err := s.position()
	var reste []byte
	if err == nil {
		reste, err = s.lireDepuis(pos)
	}
	liberer()
	if err != nil {
		return err
	}

	for {
		i := bytes.IndexByte(reste, '\n')
		if i < 0 {
			break // ligne incomplète : écriture en cours
		}
		ligne := reste[:i]
		var m agentproto.Message
		if err := json.Unmarshal(ligne, &m); err != nil {
			log.Printf("file d'événements : ligne illisible ignorée : %v", err)
		} else if err := envoyer(m); err != nil {
			return err
		}
		pos += int64(i + 1)
		reste = reste[i+1:]
		if err := s.ecrirePosition(pos); err != nil {
			return err
		}
	}
	return s.tourner(pos)
}

// tourner renomme la file entièrement envoyée si elle est trop grosse.
func (s *Spool) tourner(pos int64) error {
	if pos < tailleRotation {
		return nil
	}
	liberer, err := s.verrouiller()
	if err != nil {
		return err
	}
	defer liberer()
	st, err := os.Stat(s.chemin(fichierFile))
	if err != nil || st.Size() != pos {
		return err // un événement vient d'arriver : au prochain tour
	}
	base := "evenements-" + time.Now().UTC().Format("20060102-150405")
	cible := s.chemin(base + ".jsonl")
	for n := 2; ; n++ {
		if _, err := os.Lstat(cible); errors.Is(err, fs.ErrNotExist) {
			break
		}
		cible = s.chemin(base + "-" + strconv.Itoa(n) + ".jsonl")
	}
	if err := os.Rename(s.chemin(fichierFile), cible); err != nil {
		return err
	}
	return s.ecrirePosition(0)
}

func (s *Spool) position() (int64, error) {
	b, err := os.ReadFile(s.chemin(fichierPosition))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	pos, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || pos < 0 {
		return 0, fmt.Errorf("file d'événements : %s illisible", fichierPosition)
	}
	return pos, nil
}

func (s *Spool) ecrirePosition(pos int64) error {
	chemin := s.chemin(fichierPosition)
	if err := agentclient.EcrireFichier(chemin, []byte(strconv.FormatInt(pos, 10)+"\n")); err != nil {
		return err
	}
	return proprietaire(s.dossier, chemin)
}

func (s *Spool) lireDepuis(pos int64) ([]byte, error) {
	f, err := os.Open(s.chemin(fichierFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(pos, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// verrouFichier prend un verrou exclusif (flock) sur dossier/nom et rend
// de quoi le libérer.
func verrouFichier(dossier, nom string) (func(), error) {
	chemin := filepath.Join(dossier, nom)
	f, err := os.OpenFile(chemin, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := proprietaire(dossier, chemin); err != nil {
		f.Close()
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		unix.Flock(int(f.Fd()), unix.LOCK_UN)
		f.Close()
	}, nil
}

// proprietaire donne à chemin le propriétaire du dossier d'état quand le
// processus tourne en root (relais-agent technicien lancé par sudo) : le
// service, non root, doit pouvoir continuer à écrire.
func proprietaire(dossier, chemin string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Stat(dossier, &st); err != nil {
		return err
	}
	return os.Chown(chemin, int(st.Uid), int(st.Gid))
}
