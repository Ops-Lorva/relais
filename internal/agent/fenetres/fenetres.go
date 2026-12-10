// Package fenetres holds the box's TFTP drop windows (M2 of the v1
// audit): the TFTP server only accepts a write during an execution in
// progress (started from the hub, from an operation or from the local
// page), and only from the targeted device when its address is known:
// that of the connection (ssh:, telnet:), or the one the script passes to
// relais_ip_vers. Without a known address (console), the window is short
// and admits only one drop, held until the end of the execution (v1
// acceptance test): it is only kept if the execution succeeds and its
// source is among the addresses the script announces afterwards; coming
// from another one, it is an intruder, and the execution fails.
package fenetres

import (
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// DureeSansAdresse bounds the window of an execution whose device
// address is unknown.
const DureeSansAdresse = 5 * time.Minute

// sourcesMax bounds the addresses kept per execution.
const sourcesMax = 16

// fermeesMax bounds the closed windows waiting for Conclure; beyond it,
// the oldest is concluded as a failure (nothing held is kept).
const fermeesMax = 64

// Fenetres is the registry of open windows, per execution.
type Fenetres struct {
	mu       sync.Mutex
	ouvertes map[string]*fenetre
	// fermees: closed (Fermer), not yet concluded (Conclure), in order of
	// closing.
	fermees []fermee
	// conclues: concluded (Conclure) during the transfer of a drop admitted
	// without a known address, until the end of that transfer.
	conclues  map[string]*fenetre
	surRetenu func(Retenu, bool)
}

type fermee struct {
	id string
	w  *fenetre
}

type fenetre struct {
	ouverte time.Time
	sources map[netip.Addr]bool
	depots  int        // admitted without a known address
	anonyme netip.Addr // source of the drop admitted without a known address
	retenus []Retenu
	// enCours: drops admitted without a known address whose transfer is not
	// finished (neither Retenir, nor Abandonner, nor Rendre).
	enCours int
	// garder: verdict of Conclure, for a transfer that ends afterwards.
	garder bool
}

// Retenu is a drop admitted without a known address, kept outside the
// drops folder until the end of its execution.
type Retenu struct {
	Execution, Nom string
	Source         netip.Addr
}

// Admission says which execution expects a drop, and whether it is
// admitted without a known address (to hold: Retenir).
type Admission struct {
	ID          string
	SansAdresse bool
}

// Nouvelles returns an empty registry.
func Nouvelles() *Fenetres {
	return &Fenetres{ouvertes: map[string]*fenetre{}, conclues: map[string]*fenetre{}}
}

// SurRetenus sets what receives each held drop at the conclusion of its
// execution: garder true, it is to be uploaded; false, to be discarded.
func (f *Fenetres) SurRetenus(fn func(r Retenu, garder bool)) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.surRetenu = fn
	f.mu.Unlock()
}

// Ouvrir opens the window of execution id, with the given connection
// ("ssh:<adresse>", "telnet:<adresse>", "console:<port>" or "").
func (f *Fenetres) Ouvrir(id, connexion string, maintenant time.Time) {
	if f == nil {
		return
	}
	w := &fenetre{ouverte: maintenant, sources: map[netip.Addr]bool{}}
	if a, ok := adresseDe(connexion); ok {
		w.sources[a] = true
	}
	f.mu.Lock()
	f.ouvertes[id] = w
	f.mu.Unlock()
}

// adresseDe returns the IP address of a network connection; a host name
// gives none (the script gives it through relais_ip_vers).
func adresseDe(connexion string) (netip.Addr, bool) {
	genre, hote, ok := strings.Cut(connexion, ":")
	if !ok || (genre != "ssh" && genre != "telnet") {
		return netip.Addr{}, false
	}
	if h, _, err := net.SplitHostPort(hote); err == nil {
		hote = h
	}
	a, err := netip.ParseAddr(strings.Trim(hote, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// Ajouter also admits address a into the window of execution id
// (relais_ip_vers); nothing for an unknown execution.
func (f *Fenetres) Ajouter(id string, a netip.Addr) {
	if f == nil || !a.IsValid() {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.ouvertes[id]; w != nil && len(w.sources) < sourcesMax {
		w.sources[a.Unmap()] = true
	}
}

// Fermer closes the window of execution id: no more drops admitted; its
// held drops wait for Conclure.
func (f *Fenetres) Fermer(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	w := f.ouvertes[id]
	delete(f.ouvertes, id)
	var trop []fermee
	if w != nil {
		f.fermees = append(f.fermees, fermee{id, w})
		if n := len(f.fermees) - fermeesMax; n > 0 {
			trop = append(trop, f.fermees[:n]...)
			f.fermees = append([]fermee(nil), f.fermees[n:]...)
		}
	}
	fn := f.surRetenu
	f.mu.Unlock()
	for _, x := range trop {
		conclure(x.w, false, fn)
	}
}

// trouver returns the window of execution id, open, closed or concluded
// during a transfer; f.mu held.
func (f *Fenetres) trouver(id string) *fenetre {
	if w := f.ouvertes[id]; w != nil {
		return w
	}
	for _, x := range f.fermees {
		if x.id == id {
			return x.w
		}
	}
	return f.conclues[id]
}

// finTransfert records the end of a transfer admitted without a known
// address for id; returns true if the execution was already concluded,
// and its verdict. f.mu held.
func (f *Fenetres) finTransfert(id string, w *fenetre) (conclue, garder bool) {
	if w.enCours > 0 {
		w.enCours--
	}
	if f.conclues[id] != w {
		return false, false
	}
	if w.enCours == 0 {
		delete(f.conclues, id)
	}
	return true, w.garder
}

// Retenir records drop nom, received from source without a known
// address, for execution id; it waits for Conclure. If the execution is
// already concluded (the script returned before the end of the
// transfer), it is kept or discarded right away according to its verdict.
func (f *Fenetres) Retenir(id, nom string, source netip.Addr) {
	if f == nil {
		return
	}
	r := Retenu{Execution: id, Nom: nom, Source: source.Unmap()}
	f.mu.Lock()
	w := f.trouver(id)
	garder, maintenant := false, w == nil
	if w != nil {
		if maintenant, garder = f.finTransfert(id, w); !maintenant {
			w.retenus = append(w.retenus, r)
		}
	}
	fn := f.surRetenu
	f.mu.Unlock()
	if maintenant && fn != nil {
		fn(r, garder)
	}
}

// Abandonner records the failure of the transfer of a drop admitted
// without a known address for execution id: nothing to hold.
func (f *Fenetres) Abandonner(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.trouver(id); w != nil {
		f.finTransfert(id, w)
	}
}

// Conclure closes the window of execution id (closed or not) at its end,
// reussie if its code is 0. Returns the address of an intruder: that of
// the drop admitted without a known address when the script then
// announced other addresses; invalid otherwise. The held drops are kept
// if the execution succeeded without an intruder, discarded otherwise.
func (f *Fenetres) Conclure(id string, reussie bool) netip.Addr {
	if f == nil {
		return netip.Addr{}
	}
	f.mu.Lock()
	w := f.ouvertes[id]
	delete(f.ouvertes, id)
	for i, x := range f.fermees {
		if x.id == id {
			w = x.w
			f.fermees = append(f.fermees[:i:i], f.fermees[i+1:]...)
			break
		}
	}
	if w == nil {
		f.mu.Unlock()
		return netip.Addr{}
	}
	intrus, garder := verdict(w, reussie)
	retenus := w.retenus
	w.retenus = nil
	// A transfer not yet finished (the script returned as soon as the copy
	// was announced) will follow this verdict at its end (Retenir).
	if w.enCours > 0 {
		w.garder = garder
		f.conclues[id] = w
	}
	fn := f.surRetenu
	f.mu.Unlock()
	if fn != nil {
		for _, r := range retenus {
			fn(r, garder)
		}
	}
	return intrus
}

// verdict returns w's intruder and whether to keep its held drops.
func verdict(w *fenetre, reussie bool) (netip.Addr, bool) {
	var intrus netip.Addr
	if w.anonyme.IsValid() && len(w.sources) > 0 && !w.sources[w.anonyme] {
		intrus = w.anonyme
	}
	return intrus, reussie && !intrus.IsValid()
}

func conclure(w *fenetre, reussie bool, fn func(Retenu, bool)) {
	_, garder := verdict(w, reussie)
	if fn != nil {
		for _, r := range w.retenus {
			fn(r, garder)
		}
	}
}

// Admettre says whether a drop from source is expected, and by which
// execution: a window that knows source, otherwise a window without a
// known address, open for less than DureeSansAdresse and without a drop
// yet (this drop is then its only one).
func (f *Fenetres) Admettre(source netip.Addr, maintenant time.Time) (string, bool) {
	a, ok := f.AdmettreDepot(source, maintenant)
	return a.ID, ok
}

// AdmettreDepot is Admettre, which also says whether the drop is
// admitted without a known address: it is then to be held (Retenir)
// until Conclure.
func (f *Fenetres) AdmettreDepot(source netip.Addr, maintenant time.Time) (Admission, bool) {
	if f == nil {
		return Admission{}, false
	}
	source = source.Unmap()
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, w := range f.ouvertes {
		if w.sources[source] {
			return Admission{ID: id}, true
		}
	}
	for id, w := range f.ouvertes {
		if len(w.sources) == 0 && w.depots == 0 && maintenant.Sub(w.ouverte) < DureeSansAdresse && !maintenant.Before(w.ouverte) {
			w.depots++
			w.enCours++
			w.anonyme = source
			return Admission{ID: id, SansAdresse: true}, true
		}
	}
	return Admission{}, false
}

// Rendre gives back to the window of execution id the drop without a
// known address that Admettre counted for it, when the write is then
// refused (quota): the window keeps its single drop.
func (f *Fenetres) Rendre(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.trouver(id); w != nil {
		f.finTransfert(id, w)
	}
	if w := f.ouvertes[id]; w != nil && w.depots > 0 {
		w.depots--
		if w.depots == 0 {
			w.anonyme = netip.Addr{}
		}
	}
}
