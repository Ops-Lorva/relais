package scripts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Grouping of the lines sent to the hub (like outil.ligne).
const (
	periodeLignes = time.Second / 50
	octetsMessage = 64 << 10
)

// Brancher adds to c.Gestionnaires (already set, before c.Executer) the
// handling of scripts, execution.lancer, execution.annuler,
// cle_publication and lister; url returns the /agent/v1 base for the
// downloads and drops.
func Brancher(c *agentclient.Client, m Moteur, url func() string) {
	mo, ok := m.(*moteur)
	if !ok {
		return
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	mo.mu.Lock()
	mo.telecharger = func(ctx context.Context, p agentproto.ScriptPublie) ([]byte, error) {
		return telecharger(ctx, client, url(), c.Jeton, p)
	}
	depots := mo.aide
	mo.mu.Unlock()
	// Files dropped by the scripts (relais_deposer), and those kept offline.
	if depots != nil {
		depots.Brancher(client, url, c.Jeton)
	}
	if c.Gestionnaires == nil {
		c.Gestionnaires = map[string]func(agentproto.Message) error{}
	}
	envoyer := func(typ string, v any) {
		msg, err := agentproto.Nouveau(typ, v)
		if err == nil {
			err = c.Envoyer(msg)
		}
		if err != nil && !errors.Is(err, agentclient.ErrHorsLigne) {
			log.Printf("scripts : %s : %v", typ, err)
		}
	}
	// Tunnel open to the scripts on this kernel: logged, and told again to
	// the hub at each connection. Nothing is blocked.
	if raison := ConfinementReseau(); raison != "" {
		log.Printf("scripts : attention, %s", raison)
		avant := c.SurConnecte
		c.SurConnecte = func(envoyer func(agentproto.Message) error) {
			if avant != nil {
				avant(envoyer)
			}
			if m, err := agentproto.Nouveau(agentproto.TErreur, agentproto.Erreur{Ref: RefErreurReseau, Message: raison}); err == nil {
				envoyer(m)
			}
		}
	}
	c.Gestionnaires[agentproto.TScripts] = func(msg agentproto.Message) error {
		var s agentproto.Scripts
		if err := msg.Lire(&s); err != nil {
			return err
		}
		go func() { envoyer(agentproto.TScriptsOK, mo.recevoirListe(mo.ctx, s)) }()
		return nil
	}
	c.Gestionnaires[agentproto.TExecutionLancer] = func(msg agentproto.Message) error {
		var l agentproto.ExecutionLancer
		if err := msg.Lire(&l); err != nil {
			return err
		}
		go mo.lancerDuHub(l, envoyer)
		return nil
	}
	c.Gestionnaires[agentproto.TExecutionAnnuler] = func(msg agentproto.Message) error {
		var a agentproto.ExecutionAnnuler
		if err := msg.Lire(&a); err != nil {
			return err
		}
		mo.Annuler(a.ID)
		return nil
	}
	c.Gestionnaires[agentproto.TClePublication] = func(msg agentproto.Message) error {
		var cp agentproto.ClePublication
		if err := msg.Lire(&cp); err != nil {
			return err
		}
		envoyer(agentproto.TConfianceEtat, mo.conf.recevoir(cp, mo.maintenant()))
		return nil
	}
	c.Gestionnaires[agentproto.TListerValeurs] = func(msg agentproto.Message) error {
		var l agentproto.Lister
		if err := msg.Lire(&l); err != nil {
			return err
		}
		go func() {
			r := agentproto.Liste{ID: l.ID, Valeurs: nil}
			v, err := mo.Valeurs(mo.ctx, l.Script, l.Version, l.Champ)
			r.Valeurs = v
			if err != nil {
				r.Erreur = err.Error()
			}
			envoyer(agentproto.TListe, r)
		}()
		return nil
	}
}

// telecharger returns the archive of a published script:
// GET <base>/scripts/{slug}/{version}, agent token.
func telecharger(ctx context.Context, client *http.Client, base, jeton string, p agentproto.ScriptPublie) ([]byte, error) {
	if base == "" {
		return nil, agentclient.ErrHorsLigne
	}
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	u := strings.TrimRight(base, "/") + "/scripts/" + url.PathEscape(p.Slug) + "/" + url.PathEscape(p.Version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+jeton)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("téléchargement de %s@%s : %s", p.Slug, p.Version, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, tailleMaxArchive+1))
	if err != nil {
		return nil, err
	}
	if len(b) > tailleMaxArchive {
		return nil, fmt.Errorf("%w : %s@%s de plus de 20 Mio", ErrArchive, p.Slug, p.Version)
	}
	return b, nil
}

// recevoirListe downloads and verifies the versions missing from the
// hub's list, keeps those that pass as the only visible ones, and returns
// the acknowledgement (scripts.ok).
func (m *moteur) recevoirListe(ctx context.Context, s agentproto.Scripts) agentproto.ScriptsOK {
	m.listeMu.Lock()
	defer m.listeMu.Unlock()
	m.mu.Lock()
	tel := m.telecharger
	m.mu.Unlock()
	ok := agentproto.ScriptsOK{Version: s.Version}
	garde := agentproto.Scripts{Version: s.Version, Liste: []agentproto.ScriptPublie{}}
	for _, p := range s.Liste {
		if !m.g.present(p) {
			err := ErrIndisponible
			var b []byte
			if tel != nil {
				if b, err = tel(ctx, p); err == nil {
					err = m.g.ajouterPublie(p, b)
				}
			}
			if err != nil {
				log.Printf("scripts : %s@%s refusé : %v", p.Slug, p.Version, err)
				ok.Refuses = append(ok.Refuses, p.Slug+"@"+p.Version)
				continue
			}
		}
		garde.Liste = append(garde.Liste, p)
	}
	if err := m.g.fixerListe(garde); err != nil {
		log.Printf("scripts : liste publiée : %v", err)
	}
	return ok
}

// duHub says whether an execution of origin origine comes from
// execution.lancer: hub, or client (prepared operation, started by the
// hub at the button).
func duHub(origine string) bool {
	return origine == agentproto.OrigineHub || origine == agentproto.OrigineClient
}

// lancerDuHub starts an execution requested by the hub and relays to it
// steps, lines (grouped) and end; a refused start ends with -3. The
// received origin is kept if it is that of a start by the hub (duHub),
// "hub" otherwise: the hub can claim to be neither web nor ssh.
func (m *moteur) lancerDuHub(l agentproto.ExecutionLancer, envoyer func(string, any)) {
	origine := agentproto.OrigineHub
	if duHub(l.Origine) {
		origine = l.Origine
	}
	d := Demande{ID: l.ID, Slug: l.Script.Slug, Version: l.Script.Version, Local: l.Local, Params: l.Params, Secrets: l.Secrets,
		Connexion: l.Connexion, Destination: l.Destination, UtilisateurID: l.UtilisateurID, Origine: origine, Technicien: true}
	if !l.Local {
		d.Script = &l.Script
	}
	l.Secrets = nil
	id, err := m.Lancer(m.ctx, d)
	if err != nil {
		if m.chercher(l.ID) != nil {
			return // already started: repeated message
		}
		maintenant := m.maintenant().Unix()
		envoyer(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: l.ID, Code: agentproto.CodeLancement, DerniereErreur: err.Error(), Debut: maintenant, Fin: maintenant})
		return
	}
	etapes, lignes, fin, err := m.Suivre(id)
	if err != nil {
		return
	}
	tic := time.NewTicker(periodeLignes)
	defer tic.Stop()
	var attente []string
	taille := 0
	vider := func() {
		if len(attente) > 0 {
			envoyer(agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: attente})
			attente, taille = nil, 0
		}
	}
	for etapes != nil || lignes != nil {
		select {
		case e, ok := <-etapes:
			if !ok {
				etapes = nil
				continue
			}
			vider()
			envoyer(agentproto.TExecutionEtat, e)
		case x, ok := <-lignes:
			if !ok {
				lignes = nil
				continue
			}
			attente = append(attente, x)
			if taille += len(x) + 1; taille >= octetsMessage {
				vider()
			}
		case <-tic.C:
			vider()
		}
	}
	vider()
	envoyer(agentproto.TExecutionFin, fin())
}
