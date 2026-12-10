package aide

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Drops of the files produced by scripts (relais_deposer): received
// through the socket, kept in the agent's state
// (DossierDepots/<execution>/<name>) for as long as it takes to drop them
// at the hub (POST /agent/v1/depots). They are often device
// configurations (password hashes, SNMP communities): once accepted by
// the hub, a drop is deleted at once; refused, it is filed in .refuses/
// for on-site diagnosis and deleted after GardeDepotRefuse. Offline, it
// is kept with no age limit and dropped on resumption: a backup not
// uploaded is never lost. Nobody rereads these files on the box (neither
// local page nor menu, which show the TFTP drops); the hub, which itself
// discards a duplicate (same name, other content: 409), is their only
// trace. purger also removes the .envoyes/ of previous versions and the
// empty execution folders.
const (
	DossierDepots      = "depots-executions"
	dossierEnvoyes     = ".envoyes" // previous versions, purged
	dossierRefuses     = ".refuses"
	fichierDestination = ".destination"
	prefixeRecu        = ".recu-"
	prefixeType        = ".type-" // .type-<nom>: type of a typed drop
)

// TailleMax of a drop (agentproto.TailleMaxDepot); variable for the
// tests.
var TailleMax int64 = agentproto.TailleMaxDepot

// periodeReprise: interval between attempts at the pending drops.
var periodeReprise = time.Minute

// periodePurge: interval between purges (purger), also run at startup.
var periodePurge = time.Hour

// GardeDepotRefuse: retention of a drop refused by the hub, or of an
// interrupted reception, counted from the refusal.
const GardeDepotRefuse = 24 * time.Hour

// errHorsLigne: hub unreachable or in error, drop to retry.
var errHorsLigne = errors.New("hub injoignable")

// errRefus: the hub said no, retrying would change nothing.
var errRefus = errors.New("dépôt refusé par le hub")

// ValiderNom: name of a dropped file, without a path or a leading dot.
func ValiderNom(nom string) error {
	switch {
	case nom == "", len(nom) > 255, !utf8.ValidString(nom):
		return fmt.Errorf("nom %q invalide", nom)
	case strings.HasPrefix(nom, "."), strings.ContainsAny(nom, `/\`):
		return fmt.Errorf("nom %q invalide (ni chemin, ni point initial)", nom)
	}
	for _, r := range nom {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("nom %q invalide (caractère de contrôle)", nom)
		}
	}
	return nil
}

// Brancher gives the service the hub to drop to: HTTP client, /agent/v1
// base returned by url at each drop, box token; the pending drops go out
// at once.
func (s *Service) Brancher(client *http.Client, url func() string, jeton string) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	s.mu.Lock()
	s.hub = hub{client: client, url: url, jeton: jeton}
	s.mu.Unlock()
	go s.reprendre()
}

// Surveiller retries the pending drops and purges what must no longer
// stay (purger), from startup, until the end of ctx.
func (s *Service) Surveiller(ctx context.Context) {
	s.purger(time.Now())
	t := time.NewTicker(periodeReprise)
	defer t.Stop()
	p := time.NewTicker(periodePurge)
	defer p.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reprendre()
		case <-p.C:
			s.purger(time.Now())
		}
	}
}

// deposer receives file nom of x (blocks on r), keeps it and drops it at
// the hub; typ (optional) makes it a configuration
// (agentproto.EnteteTypeDepot), kept next to the file. Offline: kept,
// note returned.
func (s *Service) deposer(x Execution, nom, typ string, taille int64, r *bufio.Reader) (string, error) {
	if err := ValiderNom(nom); err != nil {
		return "", &echec{CodeUsage, fmt.Errorf("deposer : %w", err)}
	}
	if typ != "" && !agentproto.TypeDepotValide(typ) {
		return "", &echec{CodeUsage, fmt.Errorf("deposer : type %q inconnu (running, startup, autre)", typ)}
	}
	if taille > TailleMax {
		return "", fmt.Errorf("deposer : %s dépasse %d octets", nom, TailleMax)
	}
	dir := filepath.Join(s.c.Dossier, DossierDepots, x.ID)
	recu := filepath.Join(dir, prefixeRecu+nom)
	f, err := s.preparer(dir, nom, x.Destination, recu)
	if err != nil {
		return "", err
	}
	n, err := recevoir(r, f)
	if errF := f.Close(); err == nil {
		err = errF
	}
	if err == nil && n != taille {
		err = fmt.Errorf("taille reçue %d, %d annoncée", n, taille)
	}
	if err == nil && typ != "" {
		err = os.WriteFile(filepath.Join(dir, prefixeType+nom), []byte(typ), 0o600)
	}
	if err != nil {
		// Nothing half received stays on the card.
		os.Remove(recu)
		os.Remove(filepath.Join(dir, prefixeType+nom))
		return "", fmt.Errorf("deposer %s : %w", nom, err)
	}
	// Renamed under the lock: a retry does not drop it at the same time.
	s.depots.Lock()
	if err = os.Rename(recu, filepath.Join(dir, nom)); err == nil {
		err = s.envoyerDepot(x.ID, nom)
	}
	s.depots.Unlock()
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, errRefus), !errors.Is(err, errHorsLigne):
		return "", fmt.Errorf("deposer %s : %w", nom, err)
	}
	journaliser("dépôt %s/%s en attente : %v", x.ID, nom, err)
	return fmt.Sprintf("relais-agent aide : deposer : hub injoignable, %s gardé sur le boîtier et déposé à la reprise", nom), nil
}

// preparer creates the execution's folder, its destination and the
// reception file recu, under s.depots: a purge does not remove the folder
// in the meantime.
func (s *Service) preparer(dir, nom, destination, recu string) (*os.File, error) {
	s.depots.Lock()
	defer s.depots.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dest := filepath.Join(dir, fichierDestination)
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(dest, []byte(destination), 0o600); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"", dossierRefuses} {
		if _, err := os.Lstat(filepath.Join(dir, d, nom)); err == nil {
			return nil, fmt.Errorf("deposer : %s déjà déposé pour cette exécution", nom)
		}
	}
	return os.OpenFile(recu, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
}

// recevoir copies the blocks of r into w until the end, TailleMax at most.
func recevoir(r *bufio.Reader, w io.Writer) (int64, error) {
	var n int64
	for {
		var t Trame
		if err := LireTrame(r, &t); err != nil {
			return n, fmt.Errorf("fichier incomplet : %w", err)
		}
		if t.Fin {
			return n, nil
		}
		n += int64(len(t.D))
		if n > TailleMax {
			return n, fmt.Errorf("plus de %d octets", TailleMax)
		}
		if _, err := w.Write(t.D); err != nil {
			return n, err
		}
	}
}

// reprendre drops the pending files; stops at the first unreachable hub.
func (s *Service) reprendre() {
	s.depots.Lock()
	defer s.depots.Unlock()
	racine := filepath.Join(s.c.Dossier, DossierDepots)
	execs, _ := os.ReadDir(racine)
	for _, e := range execs {
		if !e.IsDir() {
			continue
		}
		fichiers, _ := os.ReadDir(filepath.Join(racine, e.Name()))
		for _, f := range fichiers {
			if !f.Type().IsRegular() || strings.HasPrefix(f.Name(), ".") {
				continue
			}
			err := s.envoyerDepot(e.Name(), f.Name())
			if errors.Is(err, errHorsLigne) {
				return
			}
			if err != nil {
				journaliser("dépôt %s/%s : %v", e.Name(), f.Name(), err)
			}
		}
	}
}

// envoyerDepot drops DossierDepots/id/nom at the hub; s.depots held.
func (s *Service) envoyerDepot(id, nom string) error {
	s.mu.Lock()
	h := s.hub
	s.mu.Unlock()
	base := ""
	if h.url != nil {
		base = h.url()
	}
	if base == "" || h.client == nil {
		return errHorsLigne
	}
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	dir := filepath.Join(s.c.Dossier, DossierDepots, id)
	chemin := filepath.Join(dir, nom)
	destination, err := os.ReadFile(filepath.Join(dir, fichierDestination))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	typ, err := os.ReadFile(filepath.Join(dir, prefixeType+nom))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.Open(chemin)
	if err != nil {
		return err
	}
	defer f.Close()
	somme := sha256.New()
	taille, err := io.Copy(somme, f)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/depots", io.NopCloser(f))
	if err != nil {
		return err
	}
	req.ContentLength = taille
	req.Header.Set("Authorization", "Bearer "+h.jeton)
	req.Header.Set(agentproto.EnteteExecution, id)
	req.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
	req.Header.Set(agentproto.EnteteDestination, string(destination))
	req.Header.Set(agentproto.EnteteSHA256, hex.EncodeToString(somme.Sum(nil)))
	if len(typ) > 0 {
		req.Header.Set(agentproto.EnteteTypeDepot, string(typ))
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w : %v", errHorsLigne, err)
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusCreated:
		// At the hub: nothing left to keep on the box.
		for _, p := range []string{chemin, filepath.Join(dir, prefixeType+nom)} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				journaliser("dépôt %s/%s : %v", id, nom, err)
			}
		}
		s.purgerTenu(time.Now(), id)
		return nil
	case res.StatusCode >= 500:
		return fmt.Errorf("%w : réponse %d", errHorsLigne, res.StatusCode)
	}
	// 400, 401, 404, 409, 413: final. Kept for GardeDepotRefuse from the
	// refusal, for on-site diagnosis.
	err = os.MkdirAll(filepath.Join(dir, dossierRefuses), 0o700)
	if err == nil {
		err = os.Rename(chemin, filepath.Join(dir, dossierRefuses, nom))
	}
	if err == nil {
		maintenant := time.Now()
		err = os.Chtimes(filepath.Join(dir, dossierRefuses, nom), maintenant, maintenant)
	}
	if err == nil && len(typ) > 0 {
		err = os.Rename(filepath.Join(dir, prefixeType+nom), filepath.Join(dir, dossierRefuses, prefixeType+nom))
	}
	if err != nil {
		journaliser("dépôt %s/%s : %v", id, nom, err)
	}
	return fmt.Errorf("%w (réponse %d)", errRefus, res.StatusCode)
}
