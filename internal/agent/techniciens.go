package agent

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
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

// Limites d'essais de PIN (décision 3 du jalon 2).
const (
	echecsAvantBlocage = 5                // par identifiant
	blocageInitial     = 30 * time.Second // doublé à chaque nouvel échec
	blocageMax         = 15 * time.Minute
	echecsBoitier      = 20 // tous identifiants confondus, sur fenetreBoitier
	fenetreBoitier     = time.Hour
	blocageBoitier     = 15 * time.Minute
	oubliIdentifiant   = 24 * time.Hour // compteur d'un identifiant sans essai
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

// essais est l'état des limites d'essais, dans pin_essais.json.
type essais struct {
	Identifiants map[string]*essaisIdentifiant `json:"identifiants"`
	Boitier      essaisBoitier                 `json:"boitier"`
}

type essaisIdentifiant struct {
	Echecs  int   `json:"echecs"`
	Jusqua  int64 `json:"jusqua"`  // fin du blocage, s Unix
	Dernier int64 `json:"dernier"` // dernier échec
}

type essaisBoitier struct {
	Echecs []int64 `json:"echecs"` // heures des échecs de la dernière heure
	Jusqua int64   `json:"jusqua"`
}

// EntrerTechnicien vérifie le PIN de l'identifiant saisi contre sa seule
// empreinte et écrit l'entrée ou le refus dans la file d'événements. Un
// identifiant inconnu coûte une empreinte factice et reçoit le même refus
// qu'un mauvais PIN (UtilisateurID 0, sans nom). Les limites d'essais,
// par identifiant et par boîtier, sont gardées sous verrou dans
// pin_essais.json : elles tiennent d'un processus à l'autre.
func EntrerTechnicien(dossier, identifiant, p, origine string, maintenant time.Time) (agentproto.ModeTechnicien, error) {
	saisi := strings.TrimSpace(identifiant)
	cle := strings.ToLower(saisi)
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
	n := maintenant.Unix()
	if e.Boitier.Jusqua > n {
		return agentproto.ModeTechnicien{}, ErrTropDEssais
	}
	if ei := e.Identifiants[cle]; ei != nil && ei.Jusqua > n {
		return agentproto.ModeTechnicien{}, ErrTropDEssais
	}

	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	tech, ok := verifier(liste, cle, p)
	if ok {
		delete(e.Identifiants, cle)
		mt.Action, mt.UtilisateurID, mt.Nom = "entree", tech.UtilisateurID, tech.Nom
	} else {
		e.echec(cle, maintenant)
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

// echec compte un échec pour cle et pour le boîtier, et pose les blocages.
func (e *essais) echec(cle string, maintenant time.Time) {
	n := maintenant.Unix()
	ei := e.Identifiants[cle]
	if ei == nil {
		ei = &essaisIdentifiant{}
		e.Identifiants[cle] = ei
	}
	ei.Echecs++
	ei.Dernier = n
	if ei.Echecs >= echecsAvantBlocage {
		duree := blocageInitial
		for i := echecsAvantBlocage; i < ei.Echecs && duree < blocageMax; i++ {
			duree *= 2
		}
		ei.Jusqua = maintenant.Add(min(duree, blocageMax)).Unix()
	}

	e.Boitier.Echecs = append(e.Boitier.Echecs, n)
	if len(e.Boitier.Echecs) >= echecsBoitier {
		e.Boitier.Jusqua = maintenant.Add(blocageBoitier).Unix()
		e.Boitier.Echecs = nil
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
	if e.Identifiants == nil {
		e.Identifiants = map[string]*essaisIdentifiant{}
	}
	return e, nil
}

// ecrireEssais oublie ce qui a expiré puis écrit l'état.
func ecrireEssais(dossier string, e *essais, maintenant time.Time) error {
	n := maintenant.Unix()
	for cle, ei := range e.Identifiants {
		if ei.Jusqua <= n && n-ei.Dernier > int64(oubliIdentifiant/time.Second) {
			delete(e.Identifiants, cle)
		}
	}
	recents := e.Boitier.Echecs[:0]
	for _, q := range e.Boitier.Echecs {
		if n-q < int64(fenetreBoitier/time.Second) {
			recents = append(recents, q)
		}
	}
	e.Boitier.Echecs = recents
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, fichierEssais), b)
}
