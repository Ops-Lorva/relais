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

// Files of the event queue, in the state folder.
const (
	fichierFile     = "evenements.jsonl"
	fichierPosition = "evenements.pos"
	fichierVerrou   = "evenements.lock"
	// tailleRotation: a fully sent queue that exceeds this size is renamed
	// evenements-<date>.jsonl.
	tailleRotation = 1 << 20
)

// Spool is the queue of events to report to the hub (technician mode),
// kept on disk as long as the hub is unreachable: evenements.jsonl
// append-only, evenements.pos for what has already gone out. Several
// processes may write to it (service, relais-agent technicien).
type Spool struct {
	dossier string
	mu      sync.Mutex // a single Vider at a time in the process
}

// OuvrirSpool returns the queue of the state folder.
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

// verrouiller takes the queue's inter-process lock.
func (s *Spool) verrouiller() (func(), error) {
	return verrouFichier(s.dossier, fichierVerrou)
}

// Ajouter writes m at the end of the queue.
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
	f, err := agentclient.OuvrirFichier(s.chemin(fichierFile), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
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
	return f.Close()
}

// Vider sends, in order, the events not yet sent and advances the
// position after each successful send. It stops at the first send error,
// which it returns: the rest will go at the next call.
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
			break // incomplete line: write in progress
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

// tourner renames the fully sent queue if it is too big.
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
		return err // an event has just arrived: at the next round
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
	b, err := agentclient.LireFichier(s.chemin(fichierPosition))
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
	return agentclient.EcrireFichier(s.chemin(fichierPosition), []byte(strconv.FormatInt(pos, 10)+"\n"))
}

func (s *Spool) lireDepuis(pos int64) ([]byte, error) {
	f, err := agentclient.OuvrirFichier(s.chemin(fichierFile), os.O_RDONLY, 0)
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

// verrouFichier takes an exclusive lock (flock) on dossier/nom and
// returns how to release it.
func verrouFichier(dossier, nom string) (func(), error) {
	f, err := agentclient.OuvrirFichier(filepath.Join(dossier, nom), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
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
