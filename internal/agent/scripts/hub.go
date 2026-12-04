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

// Regroupement des lignes envoyées au hub (comme outil.ligne).
const (
	periodeLignes = time.Second / 50
	octetsMessage = 64 << 10
)

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement de scripts, execution.lancer, execution.annuler,
// cle_publication et lister ; url rend la base /agent/v1 pour les
// téléchargements et dépôts.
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
	// Fichiers déposés par les scripts (relais_deposer), et ceux gardés
	// hors ligne.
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
	// Tunnel ouvert aux scripts sur ce noyau : journalisé, et redit au hub
	// à chaque connexion. Rien n'est bloqué.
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

// telecharger rend l'archive d'un script publié :
// GET <base>/scripts/{slug}/{version}, jeton d'agent.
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

// recevoirListe télécharge et vérifie les versions absentes de la liste
// du hub, garde celles qui passent comme seules visibles, et rend
// l'accusé (scripts.ok).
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

// duHub dit si une exécution d'origine origine vient d'execution.lancer :
// hub, ou client (opération préparée, lancée par le hub au bouton).
func duHub(origine string) bool {
	return origine == agentproto.OrigineHub || origine == agentproto.OrigineClient
}

// lancerDuHub lance une exécution demandée par le hub et lui en relaie
// étapes, lignes (regroupées) et fin ; un lancement refusé finit en -3.
// L'origine reçue est gardée si elle est d'un lancement par le hub
// (duHub), « hub » sinon : le hub ne peut se dire ni web ni ssh.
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
			return // déjà lancée : message répété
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
