package scripts

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Lectures gardées par le boîtier (§7.1 bis) : les interfaces et VLAN de
// la dernière exécution d'un script d'inventaire (rôle inventaire), par
// connexion, dans l'état de l'agent ; les formulaires locaux les
// proposent même hub injoignable.
const (
	fichierLectures = "scripts-lectures.json"
	maxLectures     = 32
)

// Lecture est la dernière lecture des interfaces et VLAN d'un équipement
// par une connexion (« console:console1 », « ssh:192.0.2.2 »).
type Lecture struct {
	Connexion  string
	Le         time.Time
	Interfaces []formulaire.Interface
	VLANs      []formulaire.VLAN
}

// Lecteur rend la dernière lecture faite par une connexion ; le moteur
// l'implémente (interface à part : les faux moteurs des tests n'ont pas à
// la fournir).
type Lecteur interface {
	Lecture(connexion string) (Lecture, bool)
}

var _ Lecteur = (*moteur)(nil)

type lectures struct {
	chemin string
	mu     sync.Mutex
	l      []Lecture // de la plus ancienne à la plus récente
}

// chargerLectures relit les lectures gardées ; un fichier illisible est
// oublié (ce ne sont que des listes à proposer).
func chargerLectures(dossier string) *lectures {
	x := &lectures{chemin: filepath.Join(dossier, fichierLectures)}
	b, err := agentclient.LireFichier(x.chemin)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("scripts : lectures : %v", err)
		}
		return x
	}
	if err := json.Unmarshal(b, &x.l); err != nil {
		log.Printf("scripts : lectures illisibles : %v", err)
		x.l = nil
	}
	return x
}

// noter garde les interfaces et VLAN de donnees comme lecture de la
// connexion à quand ; rien sans connexion ni interface ni VLAN.
func (x *lectures) noter(connexion string, quand time.Time, donnees []lignes.Ligne) error {
	if connexion == "" {
		return nil
	}
	is, vs := formulaire.DepuisLignes(donnees)
	if len(is) == 0 && len(vs) == 0 {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	garde := x.l[:0:0]
	for _, l := range x.l {
		if l.Connexion != connexion {
			garde = append(garde, l)
		}
	}
	garde = append(garde, Lecture{Connexion: connexion, Le: quand.Truncate(time.Second), Interfaces: is, VLANs: vs})
	if len(garde) > maxLectures {
		garde = garde[len(garde)-maxLectures:]
	}
	x.l = garde
	b, err := json.Marshal(x.l)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(x.chemin, b)
}

func (x *lectures) lecture(connexion string) (Lecture, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, l := range x.l {
		if l.Connexion == connexion {
			return l, true
		}
	}
	return Lecture{}, false
}

// Lecture rend la dernière lecture d'inventaire faite par la connexion.
func (m *moteur) Lecture(connexion string) (Lecture, bool) { return m.lues.lecture(connexion) }

// ListesLues met dans c les listes des champs source interfaces et vlans
// de man, et l'heure de leur lecture, prises dans la dernière lecture
// d'inventaire de la connexion gardée par mt (rien si mt n'en garde pas :
// listes vides, « Relire » proposé).
func ListesLues(mt Moteur, man manifeste.Manifeste, c *formulaire.Contexte, connexion string) {
	lecteur, ok := mt.(Lecteur)
	if !ok || connexion == "" {
		return
	}
	l, ok := lecteur.Lecture(connexion)
	if !ok {
		return
	}
	if c.Listes == nil {
		c.Listes = map[string][]formulaire.Option{}
	}
	if c.Lectures == nil {
		c.Lectures = map[string]time.Time{}
	}
	for _, p := range man.Parametres {
		switch p.Source {
		case formulaire.SourceInterfaces:
			c.Listes[p.ID] = formulaire.OptionsInterfaces(l.Interfaces, p.Filtre)
		case formulaire.SourceVLANs:
			c.Listes[p.ID] = formulaire.OptionsVLANs(l.VLANs)
		default:
			continue
		}
		c.Lectures[p.ID] = l.Le
	}
}

// Inventaire rend, parmi liste, le script du rôle inventaire de plus haute
// version (« Relire » sur le boîtier).
func Inventaire(liste []Script) (Script, bool) {
	var choisi Script
	ok := false
	for _, s := range liste {
		if s.Manifeste.ARole(manifeste.RoleInventaire) && (!ok || manifeste.ComparerVersions(s.Version, choisi.Version) > 0) {
			choisi, ok = s, true
		}
	}
	return choisi, ok
}
