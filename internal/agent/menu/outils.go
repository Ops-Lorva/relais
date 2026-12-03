package menu

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// errSansOutils : le service ne fournit pas les outils.
var errSansOutils = errors.New("outils indisponibles")

// Durées de capture proposées.
var dureesCapture = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

// capture : interface et durée choisies, filtre saisi (vérifié par le
// boîtier), puis suivi jusqu'à la fin ou « q ».
func (m *menu) capture() {
	titre := i18n.T(m.langue, "menu.capture")
	o := m.svc.Outils()
	if o == nil {
		m.message(titre, i18n.T(m.langue, "menu.error", errSansOutils))
		return
	}
	interfaces := m.svc.Interfaces()
	if len(interfaces) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.profile.no_interface"))
		return
	}
	i, ok := m.choisir(titre, []string{i18n.T(m.langue, "menu.capture.interface")}, interfaces, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	durees := make([]string, len(dureesCapture))
	for j, d := range dureesCapture {
		durees[j] = i18n.TN(m.langue, "menu.capture.minutes", int(d/time.Minute))
	}
	j, ok := m.choisir(titre+" · "+interfaces[i], []string{i18n.T(m.langue, "menu.capture.duration")}, durees, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	m.page(titre+" · "+interfaces[i], []string{durees[j]})
	filtre, ok := m.saisir(i18n.T(m.langue, "menu.capture.filter"))
	if !ok {
		return
	}
	id, err := o.Capturer(context.Background(), outils.Capture{Interface: interfaces[i], Filtre: filtre, Duree: dureesCapture[j]})
	if err != nil {
		m.message(titre, i18n.T(m.langue, "menu.error", err))
		return
	}
	m.suivre(titre, o, id)
}

// Profils de scan proposés.
var profilsScan = []string{"decouverte", "ports-courants", "ssh-telnet"}

// scan : profil choisi, cible saisie (vérifiée par le boîtier), puis suivi.
func (m *menu) scan() {
	titre := i18n.T(m.langue, "menu.scan")
	o := m.svc.Outils()
	if o == nil {
		m.message(titre, i18n.T(m.langue, "menu.error", errSansOutils))
		return
	}
	libelles := make([]string, len(profilsScan))
	for i, p := range profilsScan {
		libelles[i] = i18n.T(m.langue, "menu.scan.profile."+p)
	}
	i, ok := m.choisir(titre, []string{i18n.T(m.langue, "menu.scan.profile")}, libelles, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	m.page(titre+" · "+libelles[i], nil)
	cible, ok := m.saisir(i18n.T(m.langue, "menu.scan.target"))
	if !ok {
		return
	}
	id, err := o.Scanner(context.Background(), outils.Scan{Profil: profilsScan[i], Cible: cible})
	if err != nil {
		m.message(titre, i18n.T(m.langue, "menu.error", err))
		return
	}
	m.suivre(titre, o, id)
}

// suivre affiche les lignes d'un outil au fil de l'eau ; « q », Ctrl-C ou
// la fin de l'entrée l'arrêtent proprement.
func (m *menu) suivre(titre string, o outils.Outils, id string) {
	lignes, resultat, err := o.Suivre(id)
	if err != nil {
		m.message(titre, i18n.T(m.langue, "menu.error", err))
		return
	}
	m.page(titre, []string{i18n.T(m.langue, "menu.tool.stop"), ""})
	var vus []string // lignes affichées, pour la pagination
	arrete := false
	arreter := func() {
		if !arrete {
			arrete = true
			o.Arreter(id)
		}
	}
	for lignes != nil {
		// Entrée finie et outil arrêté : plus rien à lire, attendre la
		// fin de l'outil sans tourner à vide.
		if t, ok := m.l.disponible(); ok && !(arrete && m.l.fin) {
			if t.Code == toucheAnnuler || t.Code == toucheFin || (t.Code == toucheCaractere && (t.Rune == 'q' || t.Rune == 'Q')) {
				arreter()
			}
			continue
		}
		var attente <-chan morceau
		if !arrete && !m.l.fin {
			attente = m.l.demander()
		}
		select {
		case l, ok := <-lignes:
			if !ok {
				lignes = nil
				break
			}
			m.e.ligne(l)
			vus = append(vus, l)
		case x := <-attente:
			m.l.recevoir(x)
		}
	}
	r := resultat()
	fin := []string{""}
	switch {
	case r.Erreur != "":
		fin = append(fin, i18n.T(m.langue, "menu.error", r.Erreur))
	case r.Type == "scan":
		fin = append(fin, i18n.TN(m.langue, "menu.scan.hosts", len(r.Hotes)))
		for _, h := range r.Hotes {
			fin = append(fin, "  "+h.IP+" "+h.Nom+" "+h.Fabricant)
		}
		if r.Fichier != "" {
			fin = append(fin, i18n.T(m.langue, "menu.scan.done", filepath.Join(m.dossier, outils.DossierScans, r.Fichier)))
		}
	case r.Fichier != "":
		fin = append(fin, i18n.T(m.langue, "menu.capture.done", filepath.Join(m.dossier, outils.DossierCaptures, r.Fichier)))
	}
	for _, l := range fin {
		m.e.ligne(l)
	}
	m.attendreSortie(titre, append(vus, fin...))
}

// Saisies qui ramènent au menu après un outil.
var sortiesOutil = []string{"exit", "q", "quitter"}

// attendreSortie garde le résultat d'un outil à l'écran jusqu'à « exit »,
// « q » ou « quitter » puis Entrée : une touche isolée (molette de la
// souris, qui envoie des flèches sur l'écran du menu) ne l'efface plus.
// Plus haut que l'écran, il se parcourt par « p ».
func (m *menu) attendreSortie(titre string, lignes []string) {
	_, haut := m.taille()
	// Titre, ligne vide, « q : arrêter », ligne vide, puis la consigne.
	long := len(lignes)+5 > haut
	consigne := i18n.T(m.langue, "menu.tool.exit")
	if long {
		consigne = i18n.T(m.langue, "menu.tool.exit_pager")
	}
	for {
		s, _ := m.saisir(consigne)
		if m.l.fin && len(m.l.reste) == 0 {
			return
		}
		s = strings.ToLower(s)
		switch {
		case slices.Contains(sortiesOutil, s):
			return
		case long && s == "p":
			m.paginer(titre, lignes)
			m.page(titre, lignes[max(0, len(lignes)-(haut-3)):])
		}
	}
}

// paginer montre lignes page par page : ↑ ↓ une ligne, Espace la page
// suivante, b la précédente ; q, Échap ou Ctrl-C ferment.
func (m *menu) paginer(titre string, lignes []string) {
	debut := 0
	for {
		_, haut := m.taille()
		place := max(haut-4, 3)
		debut = max(0, min(debut, len(lignes)-place))
		fin := min(debut+place, len(lignes))
		m.page(titre, lignes[debut:fin])
		m.e.ligne(ansiInverse + " " + i18n.T(m.langue, "menu.pager", debut+1, fin, len(lignes)) + " " + ansiNormal)
		t := m.l.touche()
		switch {
		case t.Code == toucheHaut:
			debut--
		case t.Code == toucheBas || t.Code == toucheEntree:
			debut++
		case t.Code == toucheCaractere && t.Rune == ' ':
			debut += place
		case t.Code == toucheCaractere && (t.Rune == 'b' || t.Rune == 'B'):
			debut -= place
		case t.Code == toucheAnnuler || t.Code == toucheFin || t.Code == toucheCaractere && (t.Rune == 'q' || t.Rune == 'Q'):
			return
		}
	}
}
