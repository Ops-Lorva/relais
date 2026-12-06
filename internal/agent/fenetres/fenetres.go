// Package fenetres tient les fenêtres de dépôt TFTP du boîtier (M2 de
// l'audit v1) : le serveur TFTP n'accepte une écriture que pendant une
// exécution en cours (lancée du hub, d'une opération ou de la page
// locale), et seulement de l'équipement visé quand son adresse est
// connue : celle de la connexion (ssh:, telnet:), ou celle que le script
// passe à relais_ip_vers. Sans adresse connue (console), la fenêtre est
// courte et n'admet qu'un dépôt, retenu jusqu'à la fin de l'exécution
// (recette v1) : il n'est gardé que si l'exécution réussit et que sa
// source est parmi les adresses que le script annonce ensuite ; venu
// d'une autre, c'est un intrus, et l'exécution échoue.
package fenetres

import (
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// DureeSansAdresse borne la fenêtre d'une exécution dont l'adresse de
// l'équipement est inconnue.
const DureeSansAdresse = 5 * time.Minute

// sourcesMax borne les adresses gardées par exécution.
const sourcesMax = 16

// fermeesMax borne les fenêtres fermées en attente de Conclure ; au-delà,
// la plus ancienne est conclue en échec (rien de retenu n'est gardé).
const fermeesMax = 64

// Fenetres est le registre des fenêtres ouvertes, par exécution.
type Fenetres struct {
	mu       sync.Mutex
	ouvertes map[string]*fenetre
	// fermees : fermées (Fermer), pas encore conclues (Conclure), dans
	// l'ordre de fermeture.
	fermees []fermee
	// conclues : conclues (Conclure) pendant le transfert d'un dépôt
	// admis sans adresse connue, jusqu'à la fin de ce transfert.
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
	depots  int        // admis sans adresse connue
	anonyme netip.Addr // source du dépôt admis sans adresse connue
	retenus []Retenu
	// enCours : dépôts admis sans adresse connue dont le transfert n'est
	// pas fini (ni Retenir, ni Abandonner, ni Rendre).
	enCours int
	// garder : verdict de Conclure, pour un transfert qui finit après.
	garder bool
}

// Retenu est un dépôt admis sans adresse connue, gardé hors du dossier des
// dépôts jusqu'à la fin de son exécution.
type Retenu struct {
	Execution, Nom string
	Source         netip.Addr
}

// Admission dit quelle exécution attend un dépôt, et s'il est admis sans
// adresse connue (à retenir : Retenir).
type Admission struct {
	ID          string
	SansAdresse bool
}

// Nouvelles rend un registre vide.
func Nouvelles() *Fenetres {
	return &Fenetres{ouvertes: map[string]*fenetre{}, conclues: map[string]*fenetre{}}
}

// SurRetenus pose ce qui reçoit chaque dépôt retenu à la conclusion de son
// exécution : garder vrai, il est à remonter ; faux, à écarter.
func (f *Fenetres) SurRetenus(fn func(r Retenu, garder bool)) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.surRetenu = fn
	f.mu.Unlock()
}

// Ouvrir ouvre la fenêtre de l'exécution id, de connexion donnée
// (« ssh:<adresse> », « telnet:<adresse> », « console:<port> » ou "").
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

// adresseDe rend l'adresse IP d'une connexion réseau ; un nom d'hôte
// n'en donne pas (le script la donne par relais_ip_vers).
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

// Ajouter admet aussi l'adresse a dans la fenêtre de l'exécution id
// (relais_ip_vers) ; rien pour une exécution inconnue.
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

// Fermer ferme la fenêtre de l'exécution id : plus aucun dépôt admis ;
// ses dépôts retenus attendent Conclure.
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

// trouver rend la fenêtre de l'exécution id, ouverte, fermée ou conclue
// pendant un transfert ; f.mu tenu.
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

// finTransfert note la fin d'un transfert admis sans adresse connue pour
// id ; rend vrai si l'exécution était déjà conclue, et son verdict.
// f.mu tenu.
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

// Retenir note le dépôt nom, reçu de source sans adresse connue, pour
// l'exécution id ; il attend Conclure. L'exécution déjà conclue (le
// script a rendu la main avant la fin du transfert), il est gardé ou
// écarté tout de suite selon son verdict.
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

// Abandonner note l'échec du transfert d'un dépôt admis sans adresse
// connue pour l'exécution id : rien à retenir.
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

// Conclure clôt la fenêtre de l'exécution id (fermée ou non) à sa fin,
// reussie si son code est 0. Rend l'adresse d'un intrus : celle du dépôt
// admis sans adresse connue quand le script a ensuite annoncé d'autres
// adresses ; invalide sinon. Les dépôts retenus sont gardés si
// l'exécution a réussi sans intrus, écartés sinon.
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
	// Un transfert pas encore fini (le script a rendu la main dès la
	// copie annoncée) suivra ce verdict à sa fin (Retenir).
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

// verdict rend l'intrus de w et s'il faut garder ses dépôts retenus.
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

// Admettre dit si un dépôt de source est attendu, et par quelle
// exécution : une fenêtre qui connaît source, sinon une fenêtre sans
// adresse connue, ouverte depuis moins de DureeSansAdresse et sans dépôt
// encore (ce dépôt est alors son seul).
func (f *Fenetres) Admettre(source netip.Addr, maintenant time.Time) (string, bool) {
	a, ok := f.AdmettreDepot(source, maintenant)
	return a.ID, ok
}

// AdmettreDepot est Admettre, qui dit aussi si le dépôt est admis sans
// adresse connue : il est alors à retenir (Retenir) jusqu'à Conclure.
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

// Rendre rend à la fenêtre de l'exécution id le dépôt sans adresse connue
// qu'Admettre lui a compté, quand l'écriture est ensuite refusée (quota) :
// la fenêtre garde son unique dépôt.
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
