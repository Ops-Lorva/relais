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

// Reads kept by the box (§7.1 bis): the interfaces and VLANs of the last
// execution of an inventory script (inventory role), per connection, in
// the agent's state; the local forms offer them even with the hub
// unreachable.
const (
	fichierLectures = "scripts-lectures.json"
	maxLectures     = 32
)

// Lecture is the last read of a device's interfaces and VLANs through a
// connection ("console:console1", "ssh:192.0.2.2").
type Lecture struct {
	Connexion  string
	Le         time.Time
	Interfaces []formulaire.Interface
	VLANs      []formulaire.VLAN
}

// Lecteur returns the last read made through a connection; the engine
// implements it (separate interface: the tests' fake engines do not have
// to provide it).
type Lecteur interface {
	Lecture(connexion string) (Lecture, bool)
}

var _ Lecteur = (*moteur)(nil)

type lectures struct {
	chemin string
	mu     sync.Mutex
	l      []Lecture // from the oldest to the most recent
}

// chargerLectures rereads the kept reads; an unreadable file is
// forgotten (these are only lists to offer).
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

// noter keeps the interfaces and VLANs of donnees as the connection's
// read at quand; nothing without a connection, an interface or a VLAN.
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

// Lecture returns the last inventory read made through the connection.
func (m *moteur) Lecture(connexion string) (Lecture, bool) { return m.lues.lecture(connexion) }

// ListesLues puts into c the lists of man's interfaces and vlans source
// fields, and the time they were read, taken from the last inventory
// read of the connection kept by mt (nothing if mt keeps none: empty
// lists, "Relire" offered).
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

// Inventaire returns, among liste, the inventory-role script with the
// highest version ("Relire" on the box).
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
