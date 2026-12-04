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

// Dépôts des fichiers produits par les scripts (relais_deposer) : reçus
// par la socket, gardés dans l'état de l'agent
// (DossierDepots/<exécution>/<nom>), déposés au hub (POST
// /agent/v1/depots), puis rangés dans .envoyes/ (ou .refuses/). Hors
// ligne, gardés et déposés à la reprise. Rien n'est jamais supprimé.
const (
	DossierDepots      = "depots-executions"
	dossierEnvoyes     = ".envoyes"
	dossierRefuses     = ".refuses"
	fichierDestination = ".destination"
	prefixeRecu        = ".recu-"
	prefixeType        = ".type-" // .type-<nom> : type d'un dépôt typé
)

// TailleMax d'un dépôt (agentproto.TailleMaxDepot) ; variable pour les
// tests.
var TailleMax int64 = agentproto.TailleMaxDepot

// periodeReprise : intervalle des tentatives de dépôt en attente.
var periodeReprise = time.Minute

// errHorsLigne : hub injoignable ou en erreur, dépôt à reprendre.
var errHorsLigne = errors.New("hub injoignable")

// errRefus : le hub a répondu non, recommencer ne changerait rien.
var errRefus = errors.New("dépôt refusé par le hub")

// ValiderNom : nom d'un fichier déposé, sans chemin ni point initial.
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

// Brancher donne au service le hub où déposer : client HTTP, base
// /agent/v1 rendue par url à chaque dépôt, jeton du boîtier ; les dépôts
// en attente partent aussitôt.
func (s *Service) Brancher(client *http.Client, url func() string, jeton string) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	s.mu.Lock()
	s.hub = hub{client: client, url: url, jeton: jeton}
	s.mu.Unlock()
	go s.reprendre()
}

// Surveiller reprend les dépôts en attente jusqu'à la fin de ctx.
func (s *Service) Surveiller(ctx context.Context) {
	t := time.NewTicker(periodeReprise)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reprendre()
		}
	}
}

// deposer reçoit le fichier nom de x (blocs sur r), le garde et le
// dépose au hub ; typ (facultatif) en fait une configuration
// (agentproto.EnteteTypeDepot), gardé à côté du fichier. Hors ligne :
// gardé, note rendue.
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, fichierDestination)
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(dest, []byte(x.Destination), 0o600); err != nil {
			return "", err
		}
	}
	for _, d := range []string{"", dossierEnvoyes, dossierRefuses} {
		if _, err := os.Lstat(filepath.Join(dir, d, nom)); err == nil {
			return "", fmt.Errorf("deposer : %s déjà déposé pour cette exécution", nom)
		}
	}
	recu := filepath.Join(dir, prefixeRecu+nom)
	f, err := os.OpenFile(recu, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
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
		return "", fmt.Errorf("deposer %s : %w", nom, err)
	}
	// Renommé sous le verrou : une reprise ne le dépose pas en même temps.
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

// recevoir copie les blocs de r dans w jusqu'à la fin, TailleMax au plus.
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

// reprendre dépose les fichiers en attente ; s'arrête au premier hub
// injoignable.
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

// envoyerDepot dépose DossierDepots/id/nom au hub ; s.depots tenu.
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
	ranger := func(d string) {
		err := os.MkdirAll(filepath.Join(dir, d), 0o700)
		if err == nil {
			err = os.Rename(chemin, filepath.Join(dir, d, nom))
		}
		if err == nil && len(typ) > 0 {
			err = os.Rename(filepath.Join(dir, prefixeType+nom), filepath.Join(dir, d, prefixeType+nom))
		}
		if err != nil {
			journaliser("dépôt %s/%s : %v", id, nom, err)
		}
	}
	switch {
	case res.StatusCode == http.StatusCreated:
		ranger(dossierEnvoyes)
		return nil
	case res.StatusCode >= 500:
		return fmt.Errorf("%w : réponse %d", errHorsLigne, res.StatusCode)
	}
	// 400, 401, 404, 409, 413 : définitif.
	ranger(dossierRefuses)
	return fmt.Errorf("%w (réponse %d)", errRefus, res.StatusCode)
}
