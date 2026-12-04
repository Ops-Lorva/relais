// Package menu est le menu SSH du compte tech (relais-agent menu, lancé
// par le ForceCommand de sshd) : Réseau, Console, Fichiers, Capture, Scan,
// Hub et Shell, servis par l'API locale du boîtier. Interface texte en
// mode brut, sans bibliothèque : ANSI et termios. Le menu n'enferme
// jamais : « q » le quitte, Shell ouvre bash, une commande passée à ssh
// (scp, sftp, rsync) est exécutée telle quelle, et un terminal absent ou
// trop petit donne directement le shell.
package menu

import (
	"embed"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Shell est le shell de connexion de tech ; exit y ramène au menu.
var Shell = []string{"/bin/bash", "-l"}

// Environnement est ce que le menu reçoit de relais-agent.
type Environnement struct {
	Entree *os.File  // terminal de la session SSH
	Sortie io.Writer // idem, côté écran
	Env    func(string) string
	// Service ouvre l'API locale (local.Client sur la socket).
	Service func() (local.Service, error)
	// Lancer exécute une commande sur le terminal de la session et rend
	// son code de sortie.
	Lancer func(nom string, args ...string) (int, error)
	// Dossier est l'état de l'agent (captures/, scans/), pour montrer où
	// le résultat d'un outil est gardé ; DossierEtat si vide.
	Dossier string
}

// DossierEtat est l'état de l'agent par défaut.
const DossierEtat = "/var/lib/relais"

// Principal est relais-agent menu. Rend le code de sortie de la commande
// passée à ssh, 0 sinon.
func Principal(e Environnement) (int, error) {
	svc, errSvc := e.Service()
	lang := langue(e.Env)
	if svc != nil {
		origine, _, _ := strings.Cut(e.Env("SSH_CONNECTION"), " ")
		connexion := func(action string) {
			svc.ConnexionSSH(agentproto.SSHConnexion{Origine: origine, Action: action, Quand: time.Now().Unix()})
		}
		connexion("entree")
		defer connexion("sortie")
	}

	// scp, sftp, rsync… : exécutés tels quels, sans rien écrire autour.
	if cmd := e.Env("SSH_ORIGINAL_COMMAND"); cmd != "" {
		return e.Lancer("/bin/bash", "-c", cmd)
	}
	fd := int(e.Entree.Fd())
	cols, lignes, err := tailleTerminal(fd)
	if err != nil || cols < colonnesMin || lignes < lignesMin {
		return e.Lancer(Shell[0], Shell[1:]...)
	}
	if errSvc != nil {
		fmt.Fprintf(e.Sortie, "%s\r\n", i18n.T(lang, "menu.unavailable", errSvc))
		return e.Lancer(Shell[0], Shell[1:]...)
	}
	restaurer, err := modeBrut(fd)
	if err != nil {
		return e.Lancer(Shell[0], Shell[1:]...)
	}
	m := nouveauMenu(svc, e.Entree, e.Sortie, lang)
	if e.Dossier != "" {
		m.dossier = e.Dossier
	}
	m.taille = func() (int, int) {
		if c, l, err := tailleTerminal(fd); err == nil {
			return c, l
		}
		return cols, lignes
	}
	m.lancer = func(nom string, args ...string) (int, error) {
		restaurer()
		defer func() {
			if r, err := modeBrut(fd); err == nil {
				restaurer = r
			}
		}()
		return e.Lancer(nom, args...)
	}
	m.e.ecrire(ansiEcranMenu)
	err = m.boucle()
	m.e.ecrire(ansiEcranNormal)
	restaurer()
	return 0, err
}

// langue rend la langue du client (LC_ALL, LC_MESSAGES, LANG transmis par
// ssh), l'anglais sinon.
func langue(env func(string) string) string {
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if s := env(v); s != "" {
			s = strings.ToLower(s)
			if i := strings.IndexAny(s, "_.@-"); i >= 0 {
				s = s[:i]
			}
			for _, l := range i18n.Langues {
				if s == l {
					return l
				}
			}
			return i18n.Defaut
		}
	}
	return i18n.Defaut
}

// menu est une session du menu.
type menu struct {
	svc     local.Service
	l       *lecteur
	e       ecran
	langue  string
	dossier string         // état de l'agent
	id      local.Identite // ignorée par la socket, qui identifie elle-même
	taille  func() (cols, lignes int)
	lancer  func(nom string, args ...string) (int, error)
}

func nouveauMenu(svc local.Service, entree io.Reader, sortie io.Writer, langue string) *menu {
	return &menu{
		svc:     svc,
		l:       nouveauLecteur(entree),
		e:       ecran{w: sortie},
		langue:  langue,
		dossier: DossierEtat,
		id:      local.Identite{Identifiant: local.CompteTech, Origine: "ssh"},
		taille:  func() (int, int) { return 80, 24 },
	}
}

// boucle est le menu principal, jusqu'à « q » ou la fin de l'entrée.
func (m *menu) boucle() error {
	entrees := []struct {
		cle    string
		action func()
	}{
		{"menu.network", m.reseau},
		{"menu.console", m.console},
		{"menu.files", m.fichiers},
		{"menu.capture", m.capture},
		{"menu.scan", m.scan},
		{"menu.hub", m.hub},
		{"menu.shell", m.shell},
		{"menu.scripts", m.scripts},
	}
	noms := make([]string, len(entrees))
	for i, x := range entrees {
		noms[i] = i18n.T(m.langue, x.cle)
	}
	for {
		i, ok := m.choisir(i18n.T(m.langue, "menu.title"), m.resume(), noms, i18n.T(m.langue, "menu.quit"))
		if !ok {
			m.e.ecrire(ansiEffacer)
			return nil
		}
		entrees[i].action()
		if m.l.fin && len(m.l.reste) == 0 {
			return nil
		}
	}
}

// resume rend l'état en tête du menu principal.
func (m *menu) resume() []string {
	h := m.svc.Hub()
	etat := i18n.T(m.langue, "menu.hub.not_provisioned")
	if h.Provisionne {
		etat = i18n.T(m.langue, "menu.hub.offline")
		if h.EnLigne {
			etat = i18n.T(m.langue, "menu.hub.online", h.Chemin)
		}
	}
	r := m.svc.Etat().Reseau
	return []string{
		i18n.T(m.langue, "menu.hub") + " : " + etat,
		i18n.T(m.langue, "menu.network.profile") + " : " + valeur(r.Profil, i18n.T(m.langue, "menu.none")) + " · " + valeur(strings.Join(r.Adresses, " "), i18n.T(m.langue, "menu.none")),
	}
}

func valeur(s, defaut string) string {
	if s == "" {
		return defaut
	}
	return s
}

// nom rend le nom du boîtier pour la barre de titre.
func (m *menu) nom() string {
	if n := m.svc.Hub().Nom; n != "" {
		return n
	}
	n, _ := os.Hostname()
	return n
}

// page efface l'écran et écrit la barre de titre et les lignes.
func (m *menu) page(titre string, lignes []string) {
	m.e.ecrire(ansiEffacer)
	m.e.ligne(ansiInverse + " Relais · " + m.nom() + " · " + titre + " " + ansiNormal)
	m.e.ligne("")
	for _, l := range lignes {
		m.e.ligne(l)
	}
}

// choisir affiche une liste numérotée ; flèches et Entrée, ou chiffre.
// Rend faux pour « q », Ctrl-C, Échap ou la fin de l'entrée.
func (m *menu) choisir(titre string, info, options []string, retour string) (int, bool) {
	sel := 0
	for {
		m.page(titre, info)
		if len(info) > 0 {
			m.e.ligne("")
		}
		_, lignes := m.taille()
		place := max(lignes-len(info)-8, 3)
		debut := max(0, min(sel-place/2, len(options)-place))
		for i := debut; i < len(options) && i < debut+place; i++ {
			s := fmt.Sprintf("%d %s", i+1, options[i])
			if i == sel {
				m.e.ligne(" " + ansiInverse + " " + s + " " + ansiNormal)
			} else {
				m.e.ligne("  " + s)
			}
		}
		m.e.ligne("")
		m.e.ligne("  q " + retour)
		m.e.ligne("")
		m.e.ligne(i18n.T(m.langue, "menu.hint"))
		t := m.l.touche()
		switch t.Code {
		case toucheHaut:
			sel = (sel + len(options) - 1) % max(len(options), 1)
		case toucheBas:
			sel = (sel + 1) % max(len(options), 1)
		case toucheEntree:
			if len(options) > 0 {
				return sel, true
			}
		case toucheAnnuler, toucheFin:
			return -1, false
		case toucheCaractere:
			if t.Rune == 'q' || t.Rune == 'Q' {
				return -1, false
			}
			if n := int(t.Rune - '0'); n >= 1 && n <= len(options) && n <= 9 {
				return n - 1, true
			}
		}
	}
}

// saisir lit une ligne ; faux si abandonnée (Ctrl-C, Échap, fin).
func (m *menu) saisir(invite string) (string, bool) {
	var b []rune
	dessiner := func() { m.e.ecrire(ansiLigne + invite + " : " + string(b)) }
	dessiner()
	for {
		t := m.l.touche()
		switch t.Code {
		case toucheEntree:
			m.e.ecrire("\r\n")
			return strings.TrimSpace(string(b)), true
		case toucheEffacer:
			if len(b) > 0 {
				b = b[:len(b)-1]
			}
		case toucheAnnuler, toucheFin:
			m.e.ecrire("\r\n")
			return "", false
		case toucheCaractere:
			if len(b) < 256 {
				b = append(b, t.Rune)
			}
		}
		dessiner()
	}
}

// saisirValide redemande tant que verifier refuse la valeur.
func (m *menu) saisirValide(invite string, verifier func(string) bool) (string, bool) {
	for {
		s, ok := m.saisir(invite)
		if !ok || verifier(s) {
			return s, ok
		}
		m.e.ligne(i18n.T(m.langue, "menu.invalid"))
	}
}

// message affiche des lignes. Une seule : Entrée ramène au menu, et rien
// d'autre (la molette envoie des flèches). Plusieurs : elles restent
// jusqu'à « exit », comme le résultat d'un outil, avec la pagination.
func (m *menu) message(titre string, lignes ...string) {
	m.page(titre, lignes)
	m.e.ligne("")
	if len(lignes) > 1 {
		m.attendreSortie(titre, lignes)
		return
	}
	m.e.ligne(i18n.T(m.langue, "menu.press_enter"))
	for {
		if t := m.l.touche(); t.Code == toucheEntree || t.Code == toucheFin {
			return
		}
	}
}

// resultat affiche le succès ou l'erreur d'une action.
func (m *menu) resultat(titre string, err error, succes string) {
	if err != nil {
		m.message(titre, i18n.T(m.langue, "menu.error", err))
		return
	}
	m.message(titre, succes)
}

// shell ouvre bash ; exit ramène au menu.
func (m *menu) shell() {
	m.e.ecrire(ansiEcranNormal)
	m.e.ligne(i18n.T(m.langue, "menu.shell.return"))
	m.lancer(Shell[0], Shell[1:]...)
	m.e.ecrire(ansiEcranMenu)
}

// largeur rend le nombre de caractères affichés de s.
func largeur(s string) int { return utf8.RuneCountInString(s) }
