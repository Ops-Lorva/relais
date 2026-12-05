// Package fenetres tient les fenêtres de dépôt TFTP du boîtier (M2 de
// l'audit v1) : le serveur TFTP n'accepte une écriture que pendant une
// exécution en cours (lancée du hub, d'une opération ou de la page
// locale), et seulement de l'équipement visé quand son adresse est
// connue : celle de la connexion (ssh:, telnet:), ou celle que le script
// passe à relais_ip_vers. Sans adresse connue (console), la fenêtre est
// courte et n'admet qu'un dépôt.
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

// Fenetres est le registre des fenêtres ouvertes, par exécution.
type Fenetres struct {
	mu       sync.Mutex
	ouvertes map[string]*fenetre
}

type fenetre struct {
	ouverte time.Time
	sources map[netip.Addr]bool
	depots  int // admis sans adresse connue
}

// Nouvelles rend un registre vide.
func Nouvelles() *Fenetres {
	return &Fenetres{ouvertes: map[string]*fenetre{}}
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

// Fermer ferme la fenêtre de l'exécution id.
func (f *Fenetres) Fermer(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	delete(f.ouvertes, id)
	f.mu.Unlock()
}

// Admettre dit si un dépôt de source est attendu, et par quelle
// exécution : une fenêtre qui connaît source, sinon une fenêtre sans
// adresse connue, ouverte depuis moins de DureeSansAdresse et sans dépôt
// encore (ce dépôt est alors son seul).
func (f *Fenetres) Admettre(source netip.Addr, maintenant time.Time) (string, bool) {
	if f == nil {
		return "", false
	}
	source = source.Unmap()
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, w := range f.ouvertes {
		if w.sources[source] {
			return id, true
		}
	}
	for id, w := range f.ouvertes {
		if len(w.sources) == 0 && w.depots == 0 && maintenant.Sub(w.ouverte) < DureeSansAdresse && !maintenant.Before(w.ouverte) {
			w.depots++
			return id, true
		}
	}
	return "", false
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
	if w := f.ouvertes[id]; w != nil && w.depots > 0 {
		w.depots--
	}
}
