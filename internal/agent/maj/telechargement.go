package maj

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// Package refusals.
var (
	ErrDemande   = errors.New("maj : demande invalide")
	ErrEmpreinte = errors.New("maj : empreinte du paquet différente")
	// ErrRetrogradation: version lower than or equal to the running one.
	ErrRetrogradation = errors.New(agentproto.RaisonMajRetrogradation)
)

// enCours: an older application is considered abandoned
// (TimeoutStartSec of relais-maj.service).
const enCours = 15 * time.Minute

// suivi holds the update on the agent side: maj.agent received,
// etat.json relayed to the hub, healthy file.
type suivi struct {
	dossier string
	client  *http.Client
	url     func() string
	jeton   string
	enLigne func() bool
	periode time.Duration // periodeEtat
	version string        // versionCourante
	sante   sante

	occupe sync.Mutex   // one download at a time
	gen    atomic.Int64 // current connection: older relays stop
	reveil chan struct{}
}

// Brancher adds to c.Gestionnaires (already set, before c.Executer) the
// handling of maj.agent and, at each connection, the relay of
// maj/etat.json (maj.etat) and the write of the healthy file; url returns
// the /agent/v1 base for the download.
func Brancher(c *agentclient.Client, dossier string, url func() string) {
	brancher(c, dossier, url, versionCourante)
}

// brancher is Brancher for the agent of the given version.
func brancher(c *agentclient.Client, dossier string, url func() string, version string) {
	s := &suivi{dossier: dossier, client: c.HTTP, url: url, jeton: c.Jeton, enLigne: c.EnLigne,
		periode: periodeEtat, version: version, sante: santeDe(version), reveil: make(chan struct{}, 1)}
	if s.client == nil {
		s.client = &http.Client{Timeout: 10 * time.Minute}
	}
	if c.Gestionnaires == nil {
		c.Gestionnaires = map[string]func(agentproto.Message) error{}
	}
	c.Gestionnaires[agentproto.TMajAgent] = func(msg agentproto.Message) error {
		var m agentproto.MajAgent
		if err := msg.Lire(&m); err != nil {
			return err
		}
		go s.recevoir(m)
		return nil
	}
	avant := c.SurConnecte
	c.SurConnecte = func(envoyer func(agentproto.Message) error) {
		if avant != nil {
			avant(envoyer)
		}
		go s.relayer(s.gen.Add(1), envoyer)
		s.sante.ecrireEnFond()
	}
	// Without a link to the hub before the update, the socket and the web
	// page are enough.
	if !lienAttendu(dossier) {
		s.sante.ecrireEnFond()
	}
}

// relayer sends etat.json to the hub on connection then on each change,
// until the next connection or a refused send.
func (s *suivi) relayer(gen int64, envoyer func(agentproto.Message) error) {
	var dernier []byte
	for s.gen.Load() == gen {
		b, err := agentclient.LireFichier(filepath.Join(s.dossier, Dossier, fichierEtat))
		if err == nil && !bytes.Equal(b, dernier) {
			var e etatMaj
			if json.Unmarshal(b, &e) == nil && e.ID > 0 {
				m, err := agentproto.Nouveau(agentproto.TMajEtat, e.MajEtat)
				if err == nil && envoyer(m) != nil {
					return
				}
			}
			dernier = b
		}
		select {
		case <-time.After(s.periode):
		case <-s.reveil:
		}
	}
}

// recevoir handles maj.agent: download, check, drop; the result goes into
// etat.json, relayed to the hub.
func (s *suivi) recevoir(m agentproto.MajAgent) {
	if !s.occupe.TryLock() {
		log.Printf("maj : paquet %d ignoré, un téléchargement est en cours", m.ID)
		return
	}
	defer s.occupe.Unlock()
	if p, ok := lireEtat(s.dossier); ok && p.ID == m.ID && p.Etat == agentproto.MajApplique &&
		maintenant().Sub(time.Unix(p.Heure, 0)) < enCours {
		return
	}
	e := etatMaj{MajEtat: agentproto.MajEtat{ID: m.ID, Etat: agentproto.MajTelecharge, Version: s.version}}
	if err := s.telecharger(m); err != nil {
		log.Printf("maj : paquet %d (%s) : %v", m.ID, m.Version, err)
		e.Etat, e.Raison = agentproto.MajErreur, err.Error()
	} else if m.Version == s.version {
		e.Etat = agentproto.MajOK
	}
	if err := ecrireEtat(s.dossier, e, agentclient.EcrireFichier); err != nil {
		log.Printf("maj : %s : %v", fichierEtat, err)
	}
	select {
	case s.reveil <- struct{}{}:
	default:
	}
}

// telecharger fetches m's package (GET <base>/updates/{id}, agent token)
// and drops it; nothing to do if this version is already running.
func (s *suivi) telecharger(m agentproto.MajAgent) error {
	if m.Version == s.version {
		return nil
	}
	if err := valider(m); err != nil {
		return err
	}
	base := s.url()
	if base == "" {
		return agentclient.ErrHorsLigne
	}
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	ctx, fin := context.WithTimeout(context.Background(), 10*time.Minute)
	defer fin()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(base, "/")+"/updates/"+strconv.FormatInt(m.ID, 10), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.jeton)
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("téléchargement du paquet %d : %s", m.ID, res.Status)
	}
	return recevoirPaquet(s.dossier, m, res.Body, s.enLigne())
}

// recevoirPaquet reads m's package from r, checks its size, its hash and
// its signature (keys of confiance.json), then drops it into maj/ with
// the request that triggers relais-maj.path. lien: the agent is connected
// to the hub.
func recevoirPaquet(dossier string, m agentproto.MajAgent, r io.Reader, lien bool) error {
	if err := valider(m); err != nil {
		return err
	}
	d := filepath.Join(dossier, Dossier)
	f, err := os.CreateTemp(d, ".paquet-*")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err := verifierCopie(dossier, m, r, f); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(d, nomPaquet(m.Version, m.Arch))); err != nil {
		return err
	}
	ok = true
	j, err := json.Marshal(demande{MajAgent: m, Lien: lien})
	if err != nil {
		return err
	}
	// Written alongside then renamed: a single trigger of relais-maj.path.
	return agentclient.EcrireFichier(filepath.Join(d, FichierDemande), append(j, '\n'))
}

// verifierCopie copies m's package from r to w (announced size at most)
// and checks size, hash and signature with the confiance.json of folder
// cles (agent state, or root copy); returns the hash.
func verifierCopie(cles string, m agentproto.MajAgent, r io.Reader, w *os.File) ([]byte, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, m.Taille+1))
	if err != nil {
		return nil, err
	}
	if n != m.Taille {
		return nil, fmt.Errorf("%w : %d octets, %d annoncés", ErrEmpreinte, n, m.Taille)
	}
	somme := h.Sum(nil)
	if err := verifier(cles, m, somme); err != nil {
		return nil, err
	}
	if err := w.Sync(); err != nil {
		return nil, err
	}
	return somme, nil
}

// verifier checks the hash somme of m's package and its signature with
// the keys of the confiance.json of folder cles, reread.
func verifier(cles string, m agentproto.MajAgent, somme []byte) error {
	if hex.EncodeToString(somme) != m.SHA256 {
		return ErrEmpreinte
	}
	if err := scripts.VerifierSignature(cles, m.CleID, signature.ChargeAgent(m.Version, m.Arch, somme), m.Signature); err != nil {
		return fmt.Errorf("paquet %s : %w", m.Version, err)
	}
	return nil
}

// valider refuses a malformed update: its version and its architecture
// go into file names.
func valider(m agentproto.MajAgent) error {
	switch {
	case m.ID <= 0:
		return fmt.Errorf("%w : identifiant %d", ErrDemande, m.ID)
	case !motifVersion.MatchString(m.Version):
		return fmt.Errorf("%w : version %q", ErrDemande, m.Version)
	case !architectures[m.Arch]:
		return fmt.Errorf("%w : architecture %q", ErrDemande, m.Arch)
	case m.Taille <= 0 || m.Taille > tailleMaxPaquet:
		return fmt.Errorf("%w : taille %d", ErrDemande, m.Taille)
	}
	return nil
}

// lireEtat reads maj/etat.json.
func lireEtat(dossier string) (etatMaj, bool) {
	var e etatMaj
	b, err := agentclient.LireFichier(filepath.Join(dossier, Dossier, fichierEtat))
	if err != nil || json.Unmarshal(b, &e) != nil {
		return e, false
	}
	return e, true
}

// ecrireEtat writes maj/etat.json (current time) with ecrire.
func ecrireEtat(dossier string, e etatMaj, ecrire func(string, []byte) error) error {
	e.Heure = maintenant().Unix()
	j, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return ecrire(filepath.Join(dossier, Dossier, fichierEtat), append(j, '\n'))
}
