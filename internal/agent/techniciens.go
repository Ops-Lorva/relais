package agent

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// Fichiers des techniciens, dans le dossier d'état (0600).
const (
	fichierTechniciens = "techniciens.json"
	fichierEssais      = "pin_essais.json"
	fichierVerrouPIN   = "pin_essais.lock"
)

// Limites d'essais de PIN (décision 3 du jalon 2, revue par F5 de
// l'audit v1) : par identifiant et adresse source, par adresse source,
// et un plafond global qui ralentit les adresses en échec sans jamais
// verrouiller le boîtier.
const (
	echecsAvantBlocage = 5                // par identifiant, depuis une adresse
	echecsSource       = 10               // par adresse, tous identifiants
	blocageInitial     = 30 * time.Second // doublé à chaque nouvel échec
	blocageMax         = 15 * time.Minute
	echecsGlobal       = 20 // toutes adresses, sur fenetreGlobale
	fenetreGlobale     = time.Hour
	// ralentissement : plafond global atteint, délai entre deux essais
	// d'une adresse qui a déjà échoué ; une adresse sans échec passe.
	ralentissement   = time.Minute
	oubliIdentifiant = 24 * time.Hour // compteur sans essai
	// maxEntrees borne les compteurs gardés (paires, adresses) : au-delà,
	// les plus anciens partent.
	maxEntrees = 256
)

// ErrTropDEssais : l'identifiant ou le boîtier est bloqué pour un temps.
var ErrTropDEssais = errors.New("trop d'essais, réessayer plus tard")

// Techniciens est la liste des techniciens reçue du hub, gardée dans
// techniciens.json.
type Techniciens struct {
	dossier string

	mu    sync.Mutex
	liste agentproto.Techniciens
}

// ChargerTechniciens lit techniciens.json ; liste vide s'il n'existe pas.
func ChargerTechniciens(dossier string) (*Techniciens, error) {
	t := &Techniciens{dossier: dossier}
	l, err := lireTechniciens(dossier)
	if err != nil {
		return nil, err
	}
	t.liste = l
	return t, nil
}

func lireTechniciens(dossier string) (agentproto.Techniciens, error) {
	var l agentproto.Techniciens
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierTechniciens))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	err = json.Unmarshal(b, &l)
	return l, err
}

// Stocker remplace la liste par m.
func (t *Techniciens) Stocker(m agentproto.Techniciens) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := agentclient.EcrireFichier(filepath.Join(t.dossier, fichierTechniciens), append(b, '\n')); err != nil {
		return err
	}
	t.liste = m
	return nil
}

// Liste rend les techniciens connus.
func (t *Techniciens) Liste() []agentproto.Technicien {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]agentproto.Technicien(nil), t.liste.Liste...)
}

// Version rend la version de la liste.
func (t *Techniciens) Version() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.liste.Version
}

// Gerer traite le message techniciens du hub : stocke la liste et
// l'acquitte par envoyer.
func (t *Techniciens) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var l agentproto.Techniciens
	if err := m.Lire(&l); err != nil {
		return err
	}
	if err := t.Stocker(l); err != nil {
		return err
	}
	ok, err := agentproto.Nouveau(agentproto.TTechniciensOK, agentproto.TechniciensOK{Version: l.Version})
	if err != nil {
		return err
	}
	return envoyer(ok)
}

// essais est l'état des limites d'essais, dans pin_essais.json. Les
// compteurs d'un agent antérieur (identifiants, boitier) sont ignorés.
type essais struct {
	// Paires : identifiant (minuscules) et adresse source, « id source ».
	Paires  map[string]*compteur `json:"paires"`
	Sources map[string]*compteur `json:"sources"`
	// Global : heures des échecs de la dernière fenêtre, toutes adresses.
	Global []int64 `json:"global"`
}

// compteur : échecs consécutifs, fin du blocage et dernier échec (s Unix).
type compteur struct {
	Echecs  int   `json:"echecs"`
	Jusqua  int64 `json:"jusqua"`
	Dernier int64 `json:"dernier"`
}

// cleSource rend la clé d'une adresse source : l'adresse IPv4, le /64
// d'une IPv6 ; sinon l'origine (console locale, socket).
func cleSource(source, origine string) string {
	a, err := netip.ParseAddr(source)
	if err != nil {
		if source != "" {
			return source
		}
		return origine
	}
	a = a.Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// EntrerTechnicien vérifie le PIN de l'identifiant saisi contre sa seule
// empreinte et écrit l'entrée ou le refus dans la file d'événements. Un
// identifiant inconnu coûte une empreinte factice et reçoit le même refus
// qu'un mauvais PIN (UtilisateurID 0, sans nom). source est l'adresse du
// poste (page web, SSH), vide ou un nom pour la console. Les limites
// d'essais (par identifiant et adresse, par adresse, plafond global) sont
// gardées sous verrou dans pin_essais.json : elles tiennent d'un
// processus à l'autre.
func EntrerTechnicien(dossier, identifiant, p, origine, source string, maintenant time.Time) (agentproto.ModeTechnicien, error) {
	saisi := strings.TrimSpace(identifiant)
	cle := strings.ToLower(saisi)
	src := cleSource(source, origine)
	paire := cle + " " + src
	mt := agentproto.ModeTechnicien{Identifiant: saisi, Action: "refus", Origine: origine, Quand: maintenant.Unix()}

	liberer, err := verrouFichier(dossier, fichierVerrouPIN)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	defer liberer()
	e, err := lireEssais(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if e.retenu(paire, src, maintenant) {
		return agentproto.ModeTechnicien{}, ErrTropDEssais
	}

	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	tech, ok := verifier(liste, cle, p)
	if ok {
		// Un succès efface les échecs de la paire et de l'adresse ; ceux
		// des autres identifiants depuis cette adresse restent comptés
		// par paire.
		delete(e.Paires, paire)
		delete(e.Sources, src)
		mt.Action, mt.UtilisateurID, mt.Nom = "entree", tech.UtilisateurID, tech.Nom
	} else {
		e.echec(paire, src, maintenant)
	}
	if err := ecrireEssais(dossier, e, maintenant); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	s, err := OuvrirSpool(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	m, err := agentproto.Nouveau(agentproto.TTechnicien, mt)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if err := s.Ajouter(m); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	return mt, nil
}

// empreintePIN est pin.Empreinte, remplaçable par les tests.
var empreintePIN = pin.Empreinte

// verifier calcule une seule empreinte : celle de l'identifiant, ou une
// factice de même coût s'il est inconnu.
func verifier(liste agentproto.Techniciens, cle, p string) (agentproto.Technicien, bool) {
	var tech *agentproto.Technicien
	for i := range liste.Liste {
		if strings.ToLower(liste.Liste[i].Identifiant) == cle {
			tech = &liste.Liste[i]
			break
		}
	}
	kdf, attendue := factice(liste)
	if tech != nil {
		if e, err := base64.StdEncoding.DecodeString(tech.Empreinte); err == nil {
			kdf, attendue = tech.KDF, e
		}
	}
	// Un PIN mal formé coûte le même calcul, sur un PIN valide.
	essai, valide := p, pin.Valide(p)
	if !valide {
		essai = "000000"
	}
	calculee, err := empreintePIN(essai, kdf)
	if err != nil {
		calculee = nil
	}
	ok := pin.Egal(calculee, attendue) && valide && tech != nil && err == nil
	if !ok {
		return agentproto.Technicien{}, false
	}
	return *tech, true
}

// factice rend des paramètres de même coût que ceux de la liste, avec un
// sel aléatoire, et une empreinte qu'aucun PIN ne donne en pratique.
func factice(liste agentproto.Techniciens) (pin.Parametres, []byte) {
	kdf, err := pin.Nouveaux()
	if err != nil {
		kdf = pin.Parametres{Algo: pin.AlgoArgon2id, Sel: make([]byte, 16), Memoire: 19456, Temps: 2, Parallele: 1}
	}
	if len(liste.Liste) > 0 {
		ref := liste.Liste[0].KDF
		kdf.Algo, kdf.Memoire, kdf.Temps, kdf.Parallele = ref.Algo, ref.Memoire, ref.Temps, ref.Parallele
	}
	attendue := make([]byte, 32)
	rand.Read(attendue)
	return kdf, attendue
}

// retenu dit si un essai de la paire depuis src doit attendre : paire ou
// adresse bloquée, ou plafond global atteint et dernier échec de
// l'adresse trop récent.
func (e *essais) retenu(paire, src string, maintenant time.Time) bool {
	n := maintenant.Unix()
	if c := e.Paires[paire]; c != nil && c.Jusqua > n {
		return true
	}
	c := e.Sources[src]
	if c != nil && c.Jusqua > n {
		return true
	}
	return c != nil && e.recents(n) >= echecsGlobal && n-c.Dernier < int64(ralentissement/time.Second)
}

// recents compte les échecs globaux de la fenêtre.
func (e *essais) recents(n int64) int {
	k := 0
	for _, q := range e.Global {
		if n-q < int64(fenetreGlobale/time.Second) {
			k++
		}
	}
	return k
}

// echec compte un échec pour la paire, l'adresse et le plafond global, et
// pose les blocages, délai doublé à chaque échec au-delà du seuil.
func (e *essais) echec(paire, src string, maintenant time.Time) {
	n := maintenant.Unix()
	compter(e.Paires, paire, echecsAvantBlocage, maintenant)
	compter(e.Sources, src, echecsSource, maintenant)
	e.Global = append(e.Global, n)
}

func compter(m map[string]*compteur, cle string, seuil int, maintenant time.Time) {
	c := m[cle]
	if c == nil {
		c = &compteur{}
		m[cle] = c
	}
	c.Echecs++
	c.Dernier = maintenant.Unix()
	if c.Echecs >= seuil {
		duree := blocageInitial
		for i := seuil; i < c.Echecs && duree < blocageMax; i++ {
			duree *= 2
		}
		c.Jusqua = maintenant.Add(min(duree, blocageMax)).Unix()
	}
}

func lireEssais(dossier string) (*essais, error) {
	e := &essais{}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierEssais))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, e); err != nil {
			return nil, err
		}
	}
	if e.Paires == nil {
		e.Paires = map[string]*compteur{}
	}
	if e.Sources == nil {
		e.Sources = map[string]*compteur{}
	}
	return e, nil
}

// ecrireEssais oublie ce qui a expiré, borne les compteurs, puis écrit
// l'état.
func ecrireEssais(dossier string, e *essais, maintenant time.Time) error {
	n := maintenant.Unix()
	for _, m := range []map[string]*compteur{e.Paires, e.Sources} {
		for cle, c := range m {
			if c.Jusqua <= n && n-c.Dernier > int64(oubliIdentifiant/time.Second) {
				delete(m, cle)
			}
		}
		borner(m)
	}
	recents := e.Global[:0]
	for _, q := range e.Global {
		if n-q < int64(fenetreGlobale/time.Second) {
			recents = append(recents, q)
		}
	}
	// Au-delà du plafond, seul compte qu'il est atteint.
	if len(recents) > 2*echecsGlobal {
		recents = recents[len(recents)-2*echecsGlobal:]
	}
	e.Global = recents
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, fichierEssais), b)
}

// borner retire de m les compteurs au dernier échec le plus ancien
// jusqu'à maxEntrees.
func borner(m map[string]*compteur) {
	if len(m) <= maxEntrees {
		return
	}
	cles := make([]string, 0, len(m))
	for k := range m {
		cles = append(cles, k)
	}
	slices.SortFunc(cles, func(a, b string) int { return cmp.Compare(m[a].Dernier, m[b].Dernier) })
	for _, k := range cles[:len(cles)-maxEntrees] {
		delete(m, k)
	}
}
