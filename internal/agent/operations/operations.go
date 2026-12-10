// Package operations keeps on the box the operations prepared by the hub
// (operation, operation.annuler) and starts them at the client's button:
// operation.demarrer, then the hub's execution.lancer, secrets included
// (milestone 6, decision 6, task 5).
//
// A kept operation never carries a secret (operations.json, with no field
// for one) and lasts 7 days at most. The client chooses nothing: it
// starts the operation as prepared, and the box refuses any "client"
// execution that is not exactly the one it expects. Without a hub at
// start, nothing starts ("hub injoignable").
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fichierOperations keeps the operations, in the state folder.
const fichierOperations = "operations.json"

// States of an operation.
const (
	EtatPreparation = "preparation" // files being prepared
	EtatPrete       = "prete"       // the client can press "Démarrer"
	EtatDemarrage   = "demarrage"   // operation.demarrer sent, hub's answer expected
	EtatEnCours     = "encours"     // linked execution in progress
	EtatTerminee    = "terminee"
	EtatEchec       = "echec"
	EtatAnnulee     = "annulee"
)

// Errors told to the client (Vue.Erreur).
const (
	ErreurHub      = "hub"      // hub unreachable at the last attempt
	ErreurFichiers = "fichiers" // a file could not be prepared
	// ErreurSansReponse: no execution.lancer within delaiReponse (temporary
	// refusal from the hub); the client can retry.
	ErreurSansReponse = "reponse"
	// ErreurRefusee: operation.annuler received after the button (expired,
	// cancelled, final refusal from the hub).
	ErreurRefusee = "refusee"
)

// Bounds.
const (
	dureeMax = 7 * 24 * time.Hour // decision 6
	// delaiReponse: without an execution.lancer from the hub within this
	// delay after the button, the operation becomes ready again (hub
	// unreachable).
	delaiReponse = time.Minute
	// delaiLancement: execution accepted but never seen by the engine (start
	// impossible): failure.
	delaiLancement = 2 * time.Minute
	// finVisible: a finished operation stays displayed for this long.
	finVisible = 24 * time.Hour
	titreMax   = 200
	etapesMax  = 50
)

// Errors of Demarrer.
var (
	ErrIndisponible   = errors.New("opération inconnue, expirée, annulée ou déjà lancée")
	ErrHubInjoignable = errors.New("hub injoignable")
	ErrOccupe         = errors.New("une opération est déjà en cours")
)

// Preparer prepares a file served to devices (agent.Fichiers.Preparer).
type Preparer func(ctx context.Context, f agentproto.FichierPreparer) error

// Composants are what the service needs.
type Composants struct {
	Dossier string // agent state
	// Moteur follows the execution linked to an operation (steps, end).
	Moteur scripts.Moteur
	// Maintenant: clock; nil: time.Now.
	Maintenant func() time.Time
}

// gardee is an operation on disk. agentproto.Operation has no secret
// field; an unexpected field from the hub is lost on reading.
type gardee struct {
	agentproto.Operation
	Etat    string   `json:"etat"`
	Erreur  string   `json:"erreur,omitempty"`
	Depuis  int64    `json:"depuis"` // entry into the state
	Exec    string   `json:"exec,omitempty"`
	Statuts []string `json:"statuts,omitempty"` // per step
}

// Etape is a step as seen by the client.
type Etape struct {
	Libelle string
	Statut  string // "" upcoming, agentproto.StatutEnCours, StatutOK, StatutKO
}

// Vue is the operation shown to the client: neither parameter nor file.
type Vue struct {
	ID     int64
	Titre  string
	Etat   string
	Erreur string
	Jusqua int64
	Etapes []Etape
}

// Service holds the box's prepared operations.
type Service struct {
	c Composants

	mu       sync.Mutex
	ops      map[int64]*gardee
	ctx      context.Context
	envoyer  func(agentproto.Message) error
	preparer Preparer
}

// Nouveau returns the operations service, reread from the state folder:
// started without an answer, an operation becomes ready again; in
// progress, it was interrupted by the agent's stop.
func Nouveau(c Composants) *Service {
	if c.Maintenant == nil {
		c.Maintenant = time.Now
	}
	if c.Moteur == nil {
		c.Moteur = scripts.Indisponible{}
	}
	s := &Service{c: c, ops: map[int64]*gardee{}, ctx: context.Background()}
	b, err := agentclient.LireFichier(filepath.Join(c.Dossier, fichierOperations))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("opérations : %v", err)
	}
	var l []*gardee
	if err == nil {
		if err := json.Unmarshal(b, &l); err != nil {
			log.Printf("opérations : %s illisible : %v", fichierOperations, err)
		}
	}
	maintenant := c.Maintenant().Unix()
	for _, g := range l {
		switch g.Etat {
		case EtatDemarrage:
			g.Etat, g.Depuis = EtatPrete, maintenant
		case EtatEnCours:
			g.Etat, g.Depuis = EtatEchec, maintenant
		}
		s.ops[g.ID] = g
	}
	return s
}

// Relier gives the service the hub: envoyer (current connection, no
// queue: ErrHorsLigne offline) and the preparation of the files.
func (s *Service) Relier(ctx context.Context, envoyer func(agentproto.Message) error, preparer Preparer) {
	s.mu.Lock()
	s.ctx, s.envoyer, s.preparer = ctx, envoyer, preparer
	var aPreparer []*gardee
	for _, g := range s.ops {
		if g.Etat == EtatPreparation {
			aPreparer = append(aPreparer, g)
		}
	}
	s.mu.Unlock()
	// Preparation interrupted (cut, restart): resumed.
	for _, g := range aPreparer {
		go s.preparerFichiers(g.ID, g.Fichiers)
	}
}

// Brancher adds to c.Gestionnaires (already set, before c.Executer, after
// scripts.Brancher) the handling of operation and operation.annuler, and
// the check of client-origin execution.lancer (Accepter).
func Brancher(ctx context.Context, c *agentclient.Client, s *Service, preparer Preparer) {
	s.Relier(ctx, c.Envoyer, preparer)
	if c.Gestionnaires == nil {
		c.Gestionnaires = map[string]func(agentproto.Message) error{}
	}
	c.Gestionnaires[agentproto.TOperation] = s.Gerer
	c.Gestionnaires[agentproto.TOperationAnnuler] = s.Gerer
	avant := c.Gestionnaires[agentproto.TExecutionLancer]
	c.Gestionnaires[agentproto.TExecutionLancer] = func(m agentproto.Message) error {
		var l agentproto.ExecutionLancer
		if err := m.Lire(&l); err != nil {
			return err
		}
		if !s.Accepter(l) || avant == nil {
			return nil
		}
		return avant(m)
	}
}

// Gerer handles operation and operation.annuler.
func (s *Service) Gerer(m agentproto.Message) error {
	switch m.Type {
	case agentproto.TOperation:
		var o agentproto.Operation
		if err := m.Lire(&o); err != nil {
			return err
		}
		return s.recevoir(o)
	case agentproto.TOperationAnnuler:
		var a agentproto.OperationAnnuler
		if err := m.Lire(&a); err != nil {
			return err
		}
		s.annuler(a.ID)
	}
	return nil
}

// recevoir keeps o, bounded to 7 days, and prepares its files. An
// operation already started, finished or cancelled is not replaced.
func (s *Service) recevoir(o agentproto.Operation) error {
	maintenant := s.c.Maintenant()
	switch {
	case o.ID <= 0 || o.Script.Slug == "":
		return fmt.Errorf("opération %d incomplète", o.ID)
	case o.Script.Public != "client":
		return fmt.Errorf("opération %d : script %s réservé aux techniciens", o.ID, o.Script.Slug)
	case o.Jusqua <= maintenant.Unix():
		return fmt.Errorf("opération %d expirée", o.ID)
	}
	o.Jusqua = min(o.Jusqua, maintenant.Add(dureeMax).Unix())
	for i := range o.Fichiers {
		o.Fichiers[i].Jusqua = min(o.Fichiers[i].Jusqua, o.Jusqua)
		if o.Fichiers[i].Jusqua <= 0 {
			o.Fichiers[i].Jusqua = o.Jusqua
		}
	}
	o.Titre = tronquer(o.Titre)
	if len(o.Etapes) > etapesMax {
		o.Etapes = o.Etapes[:etapesMax]
	}
	for i := range o.Etapes {
		o.Etapes[i] = tronquer(o.Etapes[i])
	}

	s.mu.Lock()
	if g, ok := s.ops[o.ID]; ok {
		switch {
		case g.Etat != EtatPreparation && g.Etat != EtatPrete:
			s.mu.Unlock()
			return nil
		case g.Etat == EtatPrete && slices.Equal(g.Fichiers, o.Fichiers):
			// Resent on connection: same files, already ready.
			g.Operation = o
			s.ecrire()
			s.mu.Unlock()
			return nil
		}
	}
	g := &gardee{Operation: o, Etat: EtatPreparation, Depuis: maintenant.Unix()}
	if len(o.Fichiers) == 0 {
		g.Etat = EtatPrete
	}
	s.ops[o.ID] = g
	s.ecrire()
	s.mu.Unlock()
	log.Printf("opération %d (%s) reçue, valable jusqu'à %s", o.ID, o.Script.Slug, time.Unix(o.Jusqua, 0).Format(time.RFC3339))
	if len(o.Fichiers) > 0 {
		go s.preparerFichiers(o.ID, o.Fichiers)
	}
	return nil
}

func tronquer(t string) string {
	if utf8.RuneCountInString(t) <= titreMax {
		return t
	}
	return string([]rune(t)[:titreMax])
}

// preparerFichiers prepares the files of operation id like
// fichier.preparer (fichier.pret or fichier.erreur to the hub); once all
// are ready, the operation is.
func (s *Service) preparerFichiers(id int64, fichiers []agentproto.FichierPreparer) {
	s.mu.Lock()
	ctx, preparer := s.ctx, s.preparer
	s.mu.Unlock()
	if preparer == nil {
		return // resumed at the next connection (Relier)
	}
	erreur := ""
	for _, f := range fichiers {
		if err := preparer(ctx, f); err != nil {
			log.Printf("opération %d : fichier %d (%q) : %v", id, f.ID, f.Nom, err)
			erreur = ErreurFichiers
			s.envoyerAuHub(agentproto.TFichierErreur, agentproto.FichierErreur{ID: f.ID, Raison: err.Error()})
			continue
		}
		s.envoyerAuHub(agentproto.TFichierPret, agentproto.FichierPret{ID: f.ID, Nom: f.Nom})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.ops[id]
	if !ok || g.Etat != EtatPreparation {
		return
	}
	g.Erreur = erreur
	if erreur == "" {
		g.Etat, g.Depuis = EtatPrete, s.c.Maintenant().Unix()
	}
	s.ecrire()
}

// annuler removes operation id from the client's choice; an execution
// already started is handled from the hub (execution.annuler).
func (s *Service) annuler(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.ops[id]
	if !ok {
		// Cancelled before arriving: recorded, so as never to offer it.
		s.ops[id] = &gardee{Operation: agentproto.Operation{ID: id, Jusqua: s.c.Maintenant().Add(dureeMax).Unix()}, Etat: EtatAnnulee, Depuis: s.c.Maintenant().Unix()}
		s.ecrire()
		return
	}
	switch {
	case g.Etat == EtatDemarrage, g.Etat == EtatPrete && g.Erreur == ErreurSansReponse:
		// The hub's answer to the button, even after the delay (late
		// execution.lancer refused, operation closed at the hub): the client sees
		// the refusal.
		g.Erreur = ErreurRefusee
		fallthrough
	case g.Etat == EtatPreparation, g.Etat == EtatPrete:
		g.Etat, g.Depuis = EtatAnnulee, s.c.Maintenant().Unix()
		s.ecrire()
		log.Printf("opération %d annulée", id)
	}
}

// Demarrer starts operation id at the client's button: ready, neither
// expired nor cancelled, no other one in progress, hub reachable;
// operation.demarrer goes to the hub, which answers with execution.lancer.
func (s *Service) Demarrer(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maintenant := s.c.Maintenant()
	s.rafraichir(maintenant)
	g, ok := s.ops[id]
	if !ok || g.Etat != EtatPrete || maintenant.Unix() >= g.Jusqua {
		return ErrIndisponible
	}
	if s.occupe() {
		return ErrOccupe
	}
	err := agentclient.ErrHorsLigne
	if s.envoyer != nil {
		var m agentproto.Message
		if m, err = agentproto.Nouveau(agentproto.TOperationDemarrer, agentproto.OperationDemarrer{ID: id}); err == nil {
			err = s.envoyer(m)
		}
	}
	if err != nil {
		log.Printf("opération %d : démarrage impossible : %v", id, err)
		g.Erreur = ErreurHub
		s.ecrire()
		return ErrHubInjoignable
	}
	g.Etat, g.Erreur, g.Depuis = EtatDemarrage, "", maintenant.Unix()
	s.ecrire()
	log.Printf("opération %d démarrée par le client", id)
	return nil
}

// Accepter says whether execution l may start. A client-origin execution
// is only accepted if it is exactly the started operation (script,
// version, connection, parameters), which is then linked to it and
// followed; refused, the hub receives execution.fin (start impossible).
func (s *Service) Accepter(l agentproto.ExecutionLancer) bool {
	if l.Origine != agentproto.OrigineClient {
		return true
	}
	s.mu.Lock()
	maintenant := s.c.Maintenant()
	s.rafraichir(maintenant)
	var g *gardee
	for _, o := range s.ops {
		if o.Etat == EtatDemarrage && maintenant.Unix() < o.Jusqua && !l.Local &&
			l.Script.Slug == o.Script.Slug && l.Script.Version == o.Script.Version &&
			l.Connexion == o.Connexion && maps.Equal(l.Params, o.Params) {
			g = o
			break
		}
	}
	if g == nil {
		s.mu.Unlock()
		log.Printf("exécution %s refusée : aucune opération démarrée ne lui correspond", l.ID)
		s.envoyerAuHub(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: l.ID, Code: agentproto.CodeLancement,
			DerniereErreur: "aucune opération démarrée sur le boîtier", Debut: maintenant.Unix(), Fin: maintenant.Unix()})
		return false
	}
	g.Etat, g.Exec, g.Depuis = EtatEnCours, l.ID, maintenant.Unix()
	g.Statuts = make([]string, len(g.Etapes))
	s.ecrire()
	id := g.ID
	s.mu.Unlock()
	go s.suivre(id, l.ID)
	return true
}

// suivre picks up the steps and the end of execution exec, linked to
// operation id.
func (s *Service) suivre(id int64, exec string) {
	debut := time.Now()
	for {
		etapes, lignes, fin, err := s.c.Moteur.Suivre(exec)
		if err == nil {
			for etapes != nil || lignes != nil {
				select {
				case e, ok := <-etapes:
					if !ok {
						etapes = nil
						continue
					}
					s.noterEtape(id, e)
				case _, ok := <-lignes:
					if !ok {
						lignes = nil
					}
				}
			}
			s.finir(id, fin().Code == 0)
			return
		}
		// Not yet at the engine (script downloaded on demand) or never started.
		if time.Since(debut) > delaiLancement {
			s.finir(id, false)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *Service) noterEtape(id int64, e agentproto.ExecutionEtat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.ops[id]
	if !ok || e.Etape < 1 || e.Etape > len(g.Statuts) {
		return
	}
	g.Statuts[e.Etape-1] = e.Statut
	s.ecrire()
}

func (s *Service) finir(id int64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, connu := s.ops[id]
	if !connu || g.Etat != EtatEnCours {
		return
	}
	g.Etat = EtatEchec
	if ok {
		g.Etat = EtatTerminee
	}
	g.Depuis = s.c.Maintenant().Unix()
	s.ecrire()
	log.Printf("opération %d : %s", id, g.Etat)
}

// Occupe says whether an operation is started or in progress: no other
// client action meanwhile.
func (s *Service) Occupe() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rafraichir(s.c.Maintenant())
	return s.occupe()
}

func (s *Service) occupe() bool {
	for _, g := range s.ops {
		if g.Etat == EtatDemarrage || g.Etat == EtatEnCours {
			return true
		}
	}
	return false
}

// Courante returns the operation to show to the client: the one in
// progress, otherwise the oldest ready one (or being prepared), otherwise
// the last one finished less than finVisible ago.
func (s *Service) Courante() (Vue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maintenant := s.c.Maintenant()
	s.rafraichir(maintenant)
	rang := func(g *gardee) int {
		switch {
		case g.Etat == EtatDemarrage || g.Etat == EtatEnCours:
			return 3
		case maintenant.Unix() >= g.Jusqua:
			return 0
		case g.Etat == EtatPrete || g.Etat == EtatPreparation:
			return 2
		case (g.Etat == EtatTerminee || g.Etat == EtatEchec || g.Erreur == ErreurRefusee) &&
			maintenant.Unix()-g.Depuis < int64(finVisible/time.Second):
			return 1
		}
		return 0
	}
	l := make([]*gardee, 0, len(s.ops))
	for _, g := range s.ops {
		if rang(g) > 0 {
			l = append(l, g)
		}
	}
	if len(l) == 0 {
		return Vue{}, false
	}
	sort.Slice(l, func(i, j int) bool {
		if ri, rj := rang(l[i]), rang(l[j]); ri != rj {
			return ri > rj
		}
		if rang(l[i]) == 1 {
			return l[i].Depuis > l[j].Depuis
		}
		return l[i].ID < l[j].ID
	})
	g := l[0]
	v := Vue{ID: g.ID, Titre: g.Titre, Etat: g.Etat, Erreur: g.Erreur, Jusqua: g.Jusqua}
	for i, e := range g.Etapes {
		st := ""
		if i < len(g.Statuts) {
			st = g.Statuts[i]
		}
		v.Etapes = append(v.Etapes, Etape{Libelle: e, Statut: st})
	}
	return v, true
}

// rafraichir: started without an answer from the hub within delaiReponse
// (hub cut, temporary refusal), the operation becomes ready again. s.mu
// held.
func (s *Service) rafraichir(maintenant time.Time) {
	change := false
	for _, g := range s.ops {
		if g.Etat == EtatDemarrage && maintenant.Unix()-g.Depuis >= int64(delaiReponse/time.Second) {
			g.Etat, g.Erreur, g.Depuis = EtatPrete, ErreurSansReponse, maintenant.Unix()
			change = true
		}
	}
	if change {
		s.ecrire()
	}
}

// envoyerAuHub sends a message on the current connection; offline, it is
// lost (the hub rereads the state on reconnection).
func (s *Service) envoyerAuHub(typ string, v any) {
	s.mu.Lock()
	envoyer := s.envoyer
	s.mu.Unlock()
	if envoyer == nil {
		return
	}
	m, err := agentproto.Nouveau(typ, v)
	if err == nil {
		err = envoyer(m)
	}
	if err != nil && !errors.Is(err, agentclient.ErrHorsLigne) {
		log.Printf("opérations : %s : %v", typ, err)
	}
}

// ecrire keeps the non-expired operations in operations.json. s.mu held.
func (s *Service) ecrire() {
	maintenant := s.c.Maintenant().Unix()
	l := make([]*gardee, 0, len(s.ops))
	for id, g := range s.ops {
		if maintenant >= g.Jusqua && g.Etat != EtatEnCours && g.Etat != EtatDemarrage {
			delete(s.ops, id)
			continue
		}
		l = append(l, g)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
	b, err := json.MarshalIndent(l, "", "  ")
	if err == nil {
		err = agentclient.EcrireFichier(filepath.Join(s.c.Dossier, fichierOperations), append(b, '\n'))
	}
	if err != nil {
		log.Printf("opérations : %s : %v", fichierOperations, err)
	}
}
