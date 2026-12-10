// Package menu is the SSH menu of the tech account (relais-agent menu,
// started by sshd's ForceCommand): Console, Scripts, Fichiers, Profils,
// Scan, Capture, Hub and Shell, served by the box's local API, in the
// hub's look (style.go, vue.go). Text interface in raw mode, without a
// library: ANSI and termios. The menu never locks in: "q" quits it, Shell
// opens bash, a command passed to ssh (scp, sftp, rsync) is run as is,
// and a missing or too small terminal gives the shell directly.
package menu

import (
	"embed"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Shell is tech's login shell; exit there brings back to the menu.
var Shell = []string{"/bin/bash", "-l"}

// Environnement is what the menu receives from relais-agent.
type Environnement struct {
	Entree *os.File  // terminal of the SSH session
	Sortie io.Writer // same, screen side
	Env    func(string) string
	// Service opens the local API (local.Client on the socket).
	Service func() (local.Service, error)
	// Lancer runs a command on the session's terminal and returns its exit
	// code.
	Lancer func(nom string, args ...string) (int, error)
	// Dossier is the agent's state (captures/, scans/), to show where a
	// tool's result is kept; DossierEtat if empty.
	Dossier string
}

// DossierEtat is the agent's default state.
const DossierEtat = "/var/lib/relais"

// Principal is relais-agent menu. Returns the exit code of the command
// passed to ssh, 0 otherwise.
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

	// scp, sftp, rsync…: run as is, without writing anything around them.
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
	m.st = styleDepuis(e.Env)
	m.e.st = m.st
	redim := make(chan os.Signal, 1)
	signal.Notify(redim, unix.SIGWINCH)
	defer signal.Stop(redim)
	m.l.redim = redim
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

// langue returns the client's language (LC_ALL, LC_MESSAGES, LANG passed
// by ssh), English otherwise.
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

// menu is a session of the menu.
type menu struct {
	svc     local.Service
	l       *lecteur
	e       ecran
	st      style
	langue  string
	version string         // the agent's, in the header
	dossier string         // agent state
	id      local.Identite // ignored by the socket, which identifies by itself
	taille  func() (cols, lignes int)
	lancer  func(nom string, args ...string) (int, error)
}

func nouveauMenu(svc local.Service, entree io.Reader, sortie io.Writer, langue string) *menu {
	st := style{utf8: true}
	return &menu{
		svc:     svc,
		l:       nouveauLecteur(entree),
		e:       ecran{w: sortie, st: st},
		st:      st,
		langue:  langue,
		version: agent.Version,
		dossier: DossierEtat,
		id:      local.Identite{Identifiant: local.CompteTech, Origine: "ssh"},
		taille:  func() (int, int) { return 80, 24 },
	}
}

// boucle is the main menu, until "q" or the end of input.
func (m *menu) boucle() error {
	for {
		v, actions := m.accueil()
		i, ok := m.choisirVue(v)
		if !ok {
			m.e.ecrire(ansiEffacer)
			return nil
		}
		actions[i]()
		if m.l.fin && len(m.l.reste) == 0 {
			return nil
		}
	}
}

// accueil returns the main menu: state of the hub, the network and the
// consoles, then the entries by group, with their markers.
func (m *menu) accueil() (vue, []func()) {
	e := m.svc.Etat()
	_, pe := m.svc.Profils()
	mt := m.svc.Scripts()
	ports := 0
	for _, p := range e.Ports {
		if p.Adaptateur {
			ports++
		}
	}
	var console, scripts, profils []fragment
	if ports > 0 {
		console = []fragment{{texte: i18n.TN(m.langue, "menu.mark.ports", ports)}}
	}
	if n := len(mt.Lister(true)); n > 0 {
		scripts = []fragment{{texte: fmt.Sprint(n)}}
	}
	if n := len(mt.ClesEnAttente()); n > 0 {
		if len(scripts) > 0 {
			scripts = append(scripts, fragment{texte: " · "})
		}
		scripts = append(scripts, fragment{i18n.TN(m.langue, "menu.mark.keys", n), tonAttention})
	}
	switch {
	case pe.Etat == "essai" && pe.Nom != "":
		profils = []fragment{{pe.Nom, tonAttention}}
	case e.Reseau.Profil != "":
		profils = []fragment{{texte: e.Reseau.Profil}}
	}
	t := func(c string) string { return i18n.T(m.langue, c) }
	v := vue{
		etats: m.etats(e, pe),
		groupes: []groupe{
			{t("menu.group.equipment"), []entree{{t("menu.console"), console}, {t("menu.scripts"), scripts}, {nom: t("menu.files")}}},
			{t("menu.group.network"), []entree{{t("menu.profiles"), profils}, {nom: t("menu.scan")}, {nom: t("menu.capture")}}},
			{t("menu.group.box"), []entree{{nom: t("menu.hub")}, {nom: t("menu.shell")}}},
		},
		retour: t("menu.quit"),
	}
	return v, []func(){m.console, m.scripts, m.fichiers, m.reseau, m.scan, m.capture, m.hub, m.shell}
}

// etats returns the Hub, Network and Console lines, with the words and
// thresholds of the box's status page.
func (m *menu) etats(e agentproto.Etat, pe agentproto.ProfilEtat) []etat {
	t := func(c string) string { return i18n.T(m.langue, c) }
	hub := m.etatHub(m.svc.Hub())

	adresse := ""
	if len(e.Reseau.Adresses) > 0 {
		adresse, _, _ = strings.Cut(e.Reseau.Adresses[0], "/")
	}
	joindre := func(l ...string) string {
		var r []string
		for _, x := range l {
			if x != "" {
				r = append(r, x)
			}
		}
		return strings.Join(r, " ")
	}
	res := etat{nom: t("menu.network"), detail: joindre(e.Reseau.Profil, adresse)}
	switch {
	case pe.Etat == "essai":
		res.ton, res.detail = tonAttention, joindre(pe.Nom, adresse)+" · "+t("menu.status.trial")
	case adresse != "":
		res.ton = tonOK
	default:
		res.ton, res.detail = tonErreur, valeur(e.Reseau.Profil, t("menu.status.no_address"))
	}

	con := etat{nom: t("menu.console"), ton: tonOK}
	var ports []string
	for _, p := range e.Ports {
		if !p.Adaptateur {
			continue
		}
		switch {
		case !p.Repond:
			con.ton = tonErreur
			ports = append(ports, p.ID+" "+t("menu.status.silent"))
		case p.Hostname != "":
			ports = append(ports, p.ID+" "+p.Hostname)
		default:
			ports = append(ports, p.ID)
		}
	}
	con.detail = strings.Join(ports, " · ")
	if len(ports) == 0 {
		con.ton, con.detail = tonEteint, t("menu.status.no_adapter")
	}
	return []etat{hub, res, con}
}

// etatHub returns the hub's status line.
func (m *menu) etatHub(h local.EtatHub) etat {
	t := func(c string) string { return i18n.T(m.langue, c) }
	e := etat{nom: t("menu.hub")}
	switch {
	case !h.Provisionne:
		e.ton, e.detail = tonEteint, t("menu.status.unpaired")
	case h.EnLigne:
		e.ton, e.detail = tonOK, t("menu.status.online")
		if h.Chemin != "" {
			e.detail += " · " + t("menu.status.via."+h.Chemin)
		}
	default:
		e.ton, e.detail = tonErreur, t("menu.status.offline")
	}
	return e
}

func valeur(s, defaut string) string {
	if s == "" {
		return defaut
	}
	return s
}

// nom returns the box's name for the header.
func (m *menu) nom() string {
	if n := m.svc.Hub().Nom; n != "" {
		return n
	}
	n, _ := os.Hostname()
	return n
}

// page clears the screen and writes the header and the lines.
func (m *menu) page(titre string, lignes []string) {
	m.e.ecrire(ansiEffacer)
	m.e.ligne(m.entete(titre))
	m.e.ligne("")
	for _, l := range lignes {
		m.e.ligne(l)
	}
}

// saisir reads a line; false if abandoned (Ctrl-C, Esc, end).
func (m *menu) saisir(invite string) (string, bool) { return m.lire(invite, false) }

// saisirMasque reads a line without displaying it: one dot per character.
func (m *menu) saisirMasque(invite string) (string, bool) { return m.lire(invite, true) }

// lire reads a line behind its prompt. A prompt too long for the screen
// goes above, on its own lines; the input keeps its end visible.
func (m *menu) lire(invite string, masquer bool) (string, bool) {
	var b []rune
	defer clear(b)
	prefixe := invite + " : "
	if n := m.utile() - 1; visible(prefixe)+8 > n {
		for _, l := range plier(invite, n) {
			m.e.ecrire(ansiLigne + l + "\r\n")
		}
		prefixe = "› "
	}
	dessiner := func() {
		t := string(b)
		if masquer {
			t = strings.Repeat("•", len(b))
		}
		if place := m.utile() - 1 - visible(prefixe); largeur(t) > place {
			r := []rune(t)
			t = "…" + string(r[len(r)-place+1:])
		}
		m.e.ecrire(ansiLigne + prefixe + t)
	}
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

// saisirValide asks again as long as verifier refuses the value.
func (m *menu) saisirValide(invite string, verifier func(string) bool) (string, bool) {
	for {
		s, ok := m.saisir(invite)
		if !ok || verifier(s) {
			return s, ok
		}
		m.e.ligne(i18n.T(m.langue, "menu.invalid"))
	}
}

// message displays lines. A single one: Enter brings back to the menu,
// and nothing else (the mouse wheel sends arrows). Several: they stay
// until "exit", like a tool's result, with pagination.
func (m *menu) message(titre string, lignes ...string) {
	long := len(lignes) > 1
	lignes = m.plierTout(lignes)
	if long {
		m.page(titre, lignes)
		m.e.ligne("")
		m.attendreSortie(titre, lignes)
		return
	}
	for {
		m.page(titre, lignes)
		m.e.ligne("")
		m.e.ecrire(m.pied(i18n.T(m.langue, "menu.press_enter")))
		for t := m.l.touche(); t.Code != toucheTaille; t = m.l.touche() {
			if t.Code == toucheEntree || t.Code == toucheFin {
				m.e.ecrire("\r\n")
				return
			}
		}
	}
}

// signaler displays a report preceded by its dot.
func (m *menu) signaler(titre string, t ton, texte string) {
	m.message(titre, m.st.pastille(t)+" "+texte)
}

// echec displays an error, red dot.
func (m *menu) echec(titre string, err any) {
	m.signaler(titre, tonErreur, i18n.T(m.langue, "menu.error", err))
}

// resultat displays the success or the error of an action.
func (m *menu) resultat(titre string, err error, succes string) {
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.signaler(titre, tonOK, succes)
}

// shell opens bash; exit brings back to the menu.
func (m *menu) shell() {
	m.e.ecrire(ansiEcranNormal)
	m.e.ligne(i18n.T(m.langue, "menu.shell.return"))
	m.lancer(Shell[0], Shell[1:]...)
	m.e.ecrire(ansiEcranMenu)
}

// largeur returns the number of displayed characters of s.
func largeur(s string) int { return utf8.RuneCountInString(s) }
