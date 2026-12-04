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

// Refus d'un paquet.
var (
	ErrDemande   = errors.New("maj : demande invalide")
	ErrEmpreinte = errors.New("maj : empreinte du paquet différente")
	// ErrRetrogradation : version inférieure ou égale à celle qui tourne.
	ErrRetrogradation = errors.New("maj : version inférieure ou égale à celle installée")
)

// enCours : une application plus ancienne est tenue pour abandonnée
// (TimeoutStartSec de relais-maj.service).
const enCours = 15 * time.Minute

// suivi tient la mise à jour côté agent : maj.agent reçu, etat.json relayé
// au hub, fichier sain.
type suivi struct {
	dossier string
	client  *http.Client
	url     func() string
	jeton   string
	enLigne func() bool
	periode time.Duration // periodeEtat
	version string        // versionCourante
	sante   sante

	occupe sync.Mutex   // un téléchargement à la fois
	gen    atomic.Int64 // connexion courante : les relais plus anciens s'arrêtent
	reveil chan struct{}
}

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement de maj.agent et, à chaque connexion, le relais de
// maj/etat.json (maj.etat) et l'écriture du fichier sain ; url rend la
// base /agent/v1 pour le téléchargement.
func Brancher(c *agentclient.Client, dossier string, url func() string) {
	brancher(c, dossier, url, versionCourante)
}

// brancher est Brancher pour l'agent de version donnée.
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
	// Sans lien au hub avant la mise à jour, la socket et la page web
	// suffisent.
	if !lienAttendu(dossier) {
		s.sante.ecrireEnFond()
	}
}

// relayer envoie etat.json au hub à la connexion puis à chaque
// changement, jusqu'à la connexion suivante ou un envoi refusé.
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

// recevoir traite maj.agent : téléchargement, vérification, dépôt ;
// le résultat va dans etat.json, relayé au hub.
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

// telecharger récupère le paquet de m (GET <base>/updates/{id}, jeton
// d'agent) et le dépose ; rien à faire si cette version tourne déjà.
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

// recevoirPaquet lit le paquet de m depuis r, vérifie sa taille, son
// empreinte et sa signature (clés de confiance.json), puis le dépose dans
// maj/ avec la demande qui déclenche relais-maj.path. lien : l'agent est
// connecté au hub.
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
	// Écrite à côté puis renommée : un seul déclenchement de
	// relais-maj.path.
	return agentclient.EcrireFichier(filepath.Join(d, FichierDemande), append(j, '\n'))
}

// verifierCopie copie le paquet de m de r vers w (taille annoncée au
// plus) et vérifie taille, empreinte et signature avec le confiance.json
// du dossier cles (état de l'agent, ou copie root) ; rend l'empreinte.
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

// verifier contrôle l'empreinte somme du paquet de m et sa signature avec
// les clés du confiance.json du dossier cles, relues.
func verifier(cles string, m agentproto.MajAgent, somme []byte) error {
	if hex.EncodeToString(somme) != m.SHA256 {
		return ErrEmpreinte
	}
	if err := scripts.VerifierSignature(cles, m.CleID, signature.ChargeAgent(m.Version, m.Arch, somme), m.Signature); err != nil {
		return fmt.Errorf("paquet %s : %w", m.Version, err)
	}
	return nil
}

// valider refuse une mise à jour mal formée : sa version et son
// architecture entrent dans des noms de fichiers.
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

// lireEtat lit maj/etat.json.
func lireEtat(dossier string) (etatMaj, bool) {
	var e etatMaj
	b, err := agentclient.LireFichier(filepath.Join(dossier, Dossier, fichierEtat))
	if err != nil || json.Unmarshal(b, &e) != nil {
		return e, false
	}
	return e, true
}

// ecrireEtat écrit maj/etat.json (heure du moment) avec ecrire.
func ecrireEtat(dossier string, e etatMaj, ecrire func(string, []byte) error) error {
	e.Heure = maintenant().Unix()
	j, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return ecrire(filepath.Join(dossier, Dossier, fichierEtat), append(j, '\n'))
}
