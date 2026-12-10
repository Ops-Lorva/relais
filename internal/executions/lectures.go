package executions

import (
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// Lists of interfaces and VLANs read live (0.7 redesign): "Lire" launches
// the inventaire role script on a connection of the box; the @interface
// and @vlan of that execution are kept in memory for that connection,
// dureeLecture at most, never in the database (the hub keeps no
// inventory). A hub restart forgets them: read again.

// dureeLecture: beyond it, a read is no longer served.
const dureeLecture = 15 * time.Minute

// lecturesMax bounds the reads kept (and those awaited): the oldest goes
// first.
const lecturesMax = 64

// cleLecture designates a connection of a box.
type cleLecture struct {
	boitierID int64
	connexion string
}

// lecture is what was read on a connection by execution exec.
type lecture struct {
	exec       string
	interfaces []formulaire.Interface
	vlans      []formulaire.VLAN
	le         time.Time
}

// attendue is a read launched, not yet received.
type attendue struct {
	cle cleLecture
	le  time.Time
}

// lectures keeps the reads per connection and the awaited read
// executions.
type lectures struct {
	maintenant func() time.Time

	mu       sync.Mutex
	lues     map[cleLecture]lecture
	attentes map[string]attendue // by execution id
}

func nouvellesLectures(maintenant func() time.Time) *lectures {
	return &lectures{maintenant: maintenant, lues: map[cleLecture]lecture{}, attentes: map[string]attendue{}}
}

// attendre records that execution exec reads the box's connection.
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

// recevoir files the @interface and @vlan of a part of execution exec's
// lines, if it is an awaited read of this box; the rest is ignored. The
// first part replaces the connection's previous read.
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

// lue returns the read of the box's connection, if it is younger than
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

// taille returns the number of reads kept.
func (l *lectures) taille() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lues)
}
