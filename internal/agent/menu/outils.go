package menu

import (
	"context"
	"errors"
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
	arrete := false
	arreter := func() {
		if !arrete {
			arrete = true
			o.Arreter(id)
		}
	}
	for lignes != nil {
		if t, ok := m.l.disponible(); ok {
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
		case x := <-attente:
			m.l.recevoir(x)
		}
	}
	r := resultat()
	var fin []string
	switch {
	case r.Erreur != "":
		fin = append(fin, i18n.T(m.langue, "menu.error", r.Erreur))
	case r.Type == "scan":
		fin = append(fin, i18n.TN(m.langue, "menu.scan.hosts", len(r.Hotes)))
		for _, h := range r.Hotes {
			fin = append(fin, "  "+h.IP+" "+h.Nom+" "+h.Fabricant)
		}
	case r.Fichier != "":
		fin = append(fin, i18n.T(m.langue, "menu.capture.done", r.Fichier))
	}
	m.e.ligne("")
	for _, l := range fin {
		m.e.ligne(l)
	}
	m.e.ligne("")
	m.e.ligne(i18n.T(m.langue, "menu.press_key"))
	m.l.touche()
}
