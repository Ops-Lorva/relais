package menu

import (
	"fmt"
	"io"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Actions des échappements de la console, comme ceux de ssh : en début
// de ligne, ~. quitte, ~b envoie un Break, ~m prend la main, ~~ envoie ~.
const (
	actionAucune = iota
	actionSortir
	actionBreak
	actionMain
)

// echappement repère les échappements dans ce que tape le technicien.
type echappement struct {
	debutLigne bool // le dernier octet transmis termine une ligne
	tilde      bool // un ~ en début de ligne attend sa commande
}

// octet traite un octet tapé : rend ce qu'il faut transmettre à la
// console et l'action demandée.
func (e *echappement) octet(b byte) ([]byte, int) {
	if e.tilde {
		e.tilde = false
		switch b {
		case '.':
			return nil, actionSortir
		case 'b', 'B':
			return nil, actionBreak
		case 'm', 'M':
			return nil, actionMain
		case '~':
			e.debutLigne = false
			return []byte{'~'}, actionAucune
		}
		e.debutLigne = b == '\r' || b == '\n'
		return []byte{'~', b}, actionAucune
	}
	if b == '~' && e.debutLigne {
		e.tilde = true
		return nil, actionAucune
	}
	e.debutLigne = b == '\r' || b == '\n'
	return []byte{b}, actionAucune
}

// console choisit un port et y entre, jusqu'à ~.
func (m *menu) console() {
	ports := m.svc.Etat().Ports
	titre := i18n.T(m.langue, "menu.console")
	if len(ports) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.console.none"))
		return
	}
	var rangs [][]string
	for _, p := range ports {
		nom := p.Hostname
		if nom == "" {
			nom = p.Nom
		}
		rangs = append(rangs, []string{p.ID, nom})
	}
	entrees := make([]entree, len(ports))
	for i, l := range tableau(rangs, 0) {
		etat := fragment{i18n.T(m.langue, "menu.console.absent"), tonAttenue}
		if ports[i].Adaptateur {
			etat.texte = i18n.T(m.langue, "menu.console.speed", ports[i].Vitesse)
		}
		entrees[i] = entree{nom: l, repere: []fragment{etat}}
	}
	i, ok := m.choisirVue(vue{titre: titre, groupes: []groupe{{entrees: entrees}}, retour: i18n.T(m.langue, "menu.back")})
	if !ok {
		return
	}
	cols, lignes := m.taille()
	term, err := m.svc.Console(m.id, ports[i].ID, cols, lignes)
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.e.ecrire(ansiEcranNormal)
	m.e.ligne(ansiGras + ports[i].ID + " · " + i18n.T(m.langue, "menu.console.help") + ansiNormal)
	if !term.Clavier() {
		m.e.ligne(i18n.T(m.langue, "menu.console.no_keyboard"))
	}
	m.relier(term)
	m.e.ligne("")
	m.e.ligne(i18n.T(m.langue, "menu.console.closed"))
	m.e.ecrire(ansiEcranMenu)
}

// relier copie la console vers l'écran et le clavier vers la console,
// échappements traités, jusqu'à ~., la fin de la console ou de l'entrée.
func (m *menu) relier(term local.Terminal) {
	var fini sync.WaitGroup
	fini.Add(1)
	ferme := make(chan struct{})
	go func() {
		defer fini.Done()
		defer close(ferme)
		io.Copy(m.e.w, term)
	}()
	defer func() {
		term.Close()
		fini.Wait()
	}()
	e := &echappement{debutLigne: true}
	for {
		var lu []byte
		if len(m.l.reste) > 0 || m.l.fin {
			lu = m.l.octets()
		} else {
			select {
			case <-ferme:
				return
			case x := <-m.l.demander():
				m.l.recevoir(x)
				continue
			case <-m.l.redim:
				// Terminal redimensionné : la console suit.
				term.Taille(m.taille())
				continue
			}
		}
		if lu == nil {
			return
		}
		var envoi []byte
		for j, b := range lu {
			d, action := e.octet(b)
			envoi = append(envoi, d...)
			if action == actionAucune {
				continue
			}
			// Ce qui précède l'échappement part d'abord.
			if len(envoi) > 0 {
				term.Write(envoi)
				envoi = nil
			}
			var err error
			switch action {
			case actionSortir:
				m.l.rendre(lu[j+1:])
				return
			case actionBreak:
				err = term.Break()
			case actionMain:
				err = term.PrendreLaMain()
			}
			if err != nil {
				fmt.Fprintf(m.e.w, "\r\n[%s]\r\n", i18n.T(m.langue, "menu.error", err))
			}
		}
		if len(envoi) > 0 {
			if _, err := term.Write(envoi); err != nil {
				return
			}
		}
	}
}
