package executions

import (
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// Listes d'interfaces et de VLAN lues en direct (refonte 0.7) : « Lire »
// lance le script de rôle inventaire sur une connexion du boîtier ; les
// @interface et @vlan de cette exécution sont gardés en mémoire pour
// cette connexion, dureeLecture au plus, jamais en base (le hub ne tient
// aucun inventaire). Un redémarrage du hub les oublie : on relit.

// dureeLecture : au-delà, une lecture n'est plus servie.
const dureeLecture = 15 * time.Minute

// lecturesMax borne les lectures gardées (et celles attendues) : la plus
// ancienne part la première.
const lecturesMax = 64

// cleLecture désigne une connexion d'un boîtier.
type cleLecture struct {
	boitierID int64
	connexion string
}

// lecture est ce qui a été lu sur une connexion par l'exécution exec.
type lecture struct {
	exec       string
	interfaces []formulaire.Interface
	vlans      []formulaire.VLAN
	le         time.Time
}

// attendue est une lecture lancée, pas encore reçue.
type attendue struct {
	cle cleLecture
	le  time.Time
}

// lectures garde les lectures par connexion et les exécutions de lecture
// attendues.
type lectures struct {
	maintenant func() time.Time

	mu       sync.Mutex
	lues     map[cleLecture]lecture
	attentes map[string]attendue // par id d'exécution
}

func nouvellesLectures(maintenant func() time.Time) *lectures {
	return &lectures{maintenant: maintenant, lues: map[cleLecture]lecture{}, attentes: map[string]attendue{}}
}

// attendre note que l'exécution exec lit la connexion du boîtier.
func (l *lectures) attendre(exec string, boitierID int64, connexion string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attentes[exec] = attendue{cleLecture{boitierID, connexion}, l.maintenant()}
	for len(l.attentes) > lecturesMax {
		var plus string
		for id, a := range l.attentes {
			if plus == "" || a.le.Before(l.attentes[plus].le) {
				plus = id
			}
		}
		delete(l.attentes, plus)
	}
}

// recevoir range les @interface et @vlan d'une partie des lignes de
// l'exécution exec, si elle est une lecture attendue de ce boîtier ; le
// reste est ignoré. La première partie remplace la lecture précédente de
// la connexion.
func (l *lectures) recevoir(exec string, boitierID int64, ls []lignes.Ligne) {
	is, vs := formulaire.DepuisLignes(ls)
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.attentes[exec]
	if !ok || a.cle.boitierID != boitierID {
		return
	}
	lu := l.lues[a.cle]
	if lu.exec != exec {
		lu = lecture{exec: exec, le: l.maintenant()}
	}
	lu.interfaces = append(lu.interfaces, is...)
	for _, v := range vs {
		if !contientVLAN(lu.vlans, v.ID) {
			lu.vlans = append(lu.vlans, v)
		}
	}
	l.lues[a.cle] = lu
	for len(l.lues) > lecturesMax {
		var plus cleLecture
		premier := true
		for c, x := range l.lues {
			if premier || x.le.Before(l.lues[plus].le) {
				plus, premier = c, false
			}
		}
		delete(l.lues, plus)
	}
}

func contientVLAN(l []formulaire.VLAN, id int) bool {
	for _, v := range l {
		if v.ID == id {
			return true
		}
	}
	return false
}

// lue rend la lecture de la connexion du boîtier, si elle a moins de
// dureeLecture.
func (l *lectures) lue(boitierID int64, connexion string) (lecture, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := cleLecture{boitierID, connexion}
	lu, ok := l.lues[c]
	if !ok {
		return lecture{}, false
	}
	if l.maintenant().Sub(lu.le) > dureeLecture {
		delete(l.lues, c)
		return lecture{}, false
	}
	return lu, true
}

// taille rend le nombre de lectures gardées.
func (l *lectures) taille() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lues)
}
