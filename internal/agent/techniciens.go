package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"path/filepath"
	"strconv"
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
	fichierClePIN      = "pin_cle.bin" // clé du boîtier des empreintes enveloppées
	fichierEssais      = "pin_essais.json"
	fichierVerrouPIN   = "pin_essais.lock"
)

// Limites d'essais de PIN (décision 3 du jalon 2, revue par F5 de
// l'audit v1) :
//   - par identifiant et adresse source : bloqué, délai doublé jusqu'à
//     blocageMax ;
//   - par adresse source, tous identifiants : de même ;
//   - par identifiant, toutes adresses : ralenti, délai doublé jusqu'à
//     ralentiIdentifiant seulement. Un attaquant qui change d'adresse à
//     chaque essai mène au plus echecsAvantBlocage + 1 h /
//     ralentiIdentifiant = 65 essais par heure contre un identifiant ; le
//     technicien légitime, d'une autre adresse, attend au plus
//     ralentiIdentifiant, jamais blocageMax ;
//   - plafond global : au-delà de echecsGlobal échecs dans la fenêtre,
//     un essai, de toute adresse, attend ralentiGlobal après le dernier
//     échec ; le boîtier ralentit, il ne se verrouille jamais ;
//   - couple connu (recette v1) : une adresse qui a réussi une entrée avec
//     cet identifiant dans les oubliConnue n'est retenue que par son
//     couple et son adresse, pas par l'identifiant ni le plafond global :
//     sous attaque, le technicien y entre sans attendre. Ses échecs
//     comptent comme les autres (identifiant, global) : aucun budget
//     n'est rendu, sauf à qui partage l'adresse (même NAT), qui a celui du
//     couple et de l'adresse.
//
// Un compteur ne part qu'expiré (oubliIdentifiant sans échec, blocage
// fini) : table pleine, une adresse ou un couple sans compteur est
// ralenti comme au plafond global, jamais remis à zéro.
const (
	echecsAvantBlocage = 5                // par identifiant, depuis une adresse ; par identifiant
	echecsSource       = 10               // par adresse, tous identifiants
	blocageInitial     = 30 * time.Second // doublé à chaque nouvel échec
	blocageMax         = 15 * time.Minute
	ralentiIdentifiant = time.Minute // plafond du délai par identifiant
	echecsGlobal       = 20          // toutes adresses, sur fenetreGlobale
	fenetreGlobale     = time.Hour
	ralentiGlobal      = 30 * time.Second
	oubliIdentifiant   = 24 * time.Hour      // compteur sans essai
	oubliConnue        = 30 * 24 * time.Hour // couple connu sans entrée
	// maxEntrees borne les compteurs gardés par couple et par adresse.
	maxEntrees = 256
	// seauxInconnus : les identifiants inconnus partagent ces compteurs,
	// répartis par un sel propre au boîtier : la table reste bornée, et
	// un inconnu est ralenti comme un connu (pas d'oracle).
	seauxInconnus = 64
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

// Stocker remplace la liste par m. La clé du boîtier d'une liste
// enveloppée est gardée à part (fichierClePIN), jamais dans la liste.
func (t *Techniciens) Stocker(m agentproto.Techniciens) error {
	if m.Cle != "" {
		cle, err := base64.StdEncoding.DecodeString(m.Cle)
		if err != nil || len(cle) != pin.TailleCleBoitier {
			return errors.New("clé du boîtier illisible")
		}
		if err := agentclient.EcrireFichier(filepath.Join(t.dossier, fichierClePIN), cle); err != nil {
			return err
		}
		m.Cle, m.Enveloppe = "", true
	}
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
	// ParIdentifiant : identifiant connu (minuscules), ou « ?n » pour le
	// seau n des identifiants inconnus (cleIdentifiant).
	ParIdentifiant map[string]*compteur `json:"par_identifiant"`
	Sel            []byte               `json:"sel"`
	// Connues : couples (« id source ») qui ont réussi une entrée, heure
	// de la dernière, au plus maxEntrees.
	Connues map[string]int64 `json:"connues"`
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

// cleIdentifiant rend la clé du compteur par identifiant : cle si elle
// est connue de la liste, sinon un des seauxInconnus, choisi par le sel.
func (e *essais) cleIdentifiant(liste agentproto.Techniciens, cle string) string {
	for _, t := range liste.Liste {
		if strings.ToLower(t.Identifiant) == cle {
			return cle
		}
	}
	h := hmac.New(sha256.New, e.Sel)
	h.Write([]byte(cle))
	return "?" + strconv.Itoa(int(binary.BigEndian.Uint32(h.Sum(nil))%seauxInconnus))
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
	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	ident := e.cleIdentifiant(liste, cle)
	if e.retenu(paire, src, ident, maintenant) {
		return agentproto.ModeTechnicien{}, ErrTropDEssais
	}

	tech, ok := verifier(liste, lireClePIN(dossier, liste), cle, p)
	if ok {
		// Un succès n'efface que les échecs du couple : ceux de l'adresse
		// et de l'identifiant restent, un compte connu ne rend pas
		// d'essais contre les autres.
		delete(e.Paires, paire)
		e.connaitre(paire, maintenant)
		mt.Action, mt.UtilisateurID, mt.Nom = "entree", tech.UtilisateurID, tech.Nom
	} else {
		e.echec(paire, src, ident, maintenant)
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

// lireClePIN rend la clé du boîtier d'une liste enveloppée, nil sinon ou
// si elle manque (aucun PIN n'est alors accepté).
func lireClePIN(dossier string, liste agentproto.Techniciens) []byte {
	if !liste.Enveloppe {
		return nil
	}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierClePIN))
	if err != nil || len(b) != pin.TailleCleBoitier {
		return nil
	}
	return b
}

// verifier calcule une seule empreinte : celle de l'identifiant, ou une
// factice de même coût s'il est inconnu. Une liste enveloppée se compare
// avec la clé du boîtier cleBoitier ; sans elle, rien n'est accepté.
func verifier(liste agentproto.Techniciens, cleBoitier []byte, cle, p string) (agentproto.Technicien, bool) {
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
	sansCle := false
	if liste.Enveloppe {
		sansCle = cleBoitier == nil
		calculee = pin.Envelopper(cleBoitier, calculee)
	}
	ok := pin.Egal(calculee, attendue) && valide && tech != nil && err == nil && !sansCle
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

// retenu dit si un essai de la paire depuis src, pour l'identifiant
// ident, doit attendre : couple, adresse ou identifiant bloqués ; ou
// plafond global atteint, ou couple ou adresse sans compteur dans une
// table pleine, et dernier échec du boîtier trop récent.
func (e *essais) retenu(paire, src, ident string, maintenant time.Time) bool {
	n := maintenant.Unix()
	// Couple connu, qui a un compteur ou de la place pour en avoir un :
	// ses seuls compteurs (sans compteur possible, il serait sans limite).
	if q, ok := e.Connues[paire]; ok && n-q <= int64(oubliConnue/time.Second) &&
		(e.Paires[paire] != nil || len(e.Paires) < maxEntrees) && (e.Sources[src] != nil || len(e.Sources) < maxEntrees) {
		for _, c := range []*compteur{e.Paires[paire], e.Sources[src]} {
			if c != nil && c.Jusqua > n {
				return true
			}
		}
		return false
	}
	for _, c := range []*compteur{e.Paires[paire], e.Sources[src], e.ParIdentifiant[ident]} {
		if c != nil && c.Jusqua > n {
			return true
		}
	}
	pleine := (e.Paires[paire] == nil && len(e.Paires) >= maxEntrees) ||
		(e.Sources[src] == nil && len(e.Sources) >= maxEntrees)
	if !pleine && e.recents(n) < echecsGlobal {
		return false
	}
	return len(e.Global) > 0 && n-e.Global[len(e.Global)-1] < int64(ralentiGlobal/time.Second)
}

// connaitre note l'entrée réussie du couple ; table pleine, le couple
// connu le plus ancien est oublié (il perd son budget propre, n'en gagne
// aucun).
func (e *essais) connaitre(paire string, maintenant time.Time) {
	if _, ok := e.Connues[paire]; !ok && len(e.Connues) >= maxEntrees {
		ancien, q := "", int64(0)
		for c, v := range e.Connues {
			if ancien == "" || v < q {
				ancien, q = c, v
			}
		}
		delete(e.Connues, ancien)
	}
	e.Connues[paire] = maintenant.Unix()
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

// echec compte un échec pour le couple, l'adresse, l'identifiant et le
// plafond global, et pose les blocages, délai doublé à chaque échec
// au-delà du seuil. Table pleine, un couple ou une adresse sans compteur
// n'en reçoit pas : ils restent ralentis par retenu.
func (e *essais) echec(paire, src, ident string, maintenant time.Time) {
	compter(e.Paires, paire, echecsAvantBlocage, blocageMax, maintenant)
	compter(e.Sources, src, echecsSource, blocageMax, maintenant)
	compter(e.ParIdentifiant, ident, echecsAvantBlocage, ralentiIdentifiant, maintenant)
	e.Global = append(e.Global, maintenant.Unix())
}

func compter(m map[string]*compteur, cle string, seuil int, plafond time.Duration, maintenant time.Time) {
	c := m[cle]
	if c == nil {
		if len(m) >= maxEntrees {
			return
		}
		c = &compteur{}
		m[cle] = c
	}
	c.Echecs++
	c.Dernier = maintenant.Unix()
	if c.Echecs >= seuil {
		duree := blocageInitial
		for i := seuil; i < c.Echecs && duree < plafond; i++ {
			duree *= 2
		}
		c.Jusqua = maintenant.Add(min(duree, plafond)).Unix()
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
	if e.ParIdentifiant == nil {
		e.ParIdentifiant = map[string]*compteur{}
	}
	if e.Connues == nil {
		e.Connues = map[string]int64{}
	}
	if len(e.Sel) == 0 {
		e.Sel = make([]byte, 16)
		rand.Read(e.Sel)
	}
	return e, nil
}

// ecrireEssais oublie les compteurs expirés, puis écrit l'état. Aucun
// compteur en cours n'est oublié : compter n'en crée plus au-delà de
// maxEntrees.
func ecrireEssais(dossier string, e *essais, maintenant time.Time) error {
	n := maintenant.Unix()
	for _, m := range []map[string]*compteur{e.Paires, e.Sources, e.ParIdentifiant} {
		for cle, c := range m {
			if c.Jusqua <= n && n-c.Dernier > int64(oubliIdentifiant/time.Second) {
				delete(m, cle)
			}
		}
	}
	for c, q := range e.Connues {
		if n-q > int64(oubliConnue/time.Second) {
			delete(e.Connues, c)
		}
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
