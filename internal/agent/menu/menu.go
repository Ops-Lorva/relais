// Package menu est le menu SSH du compte tech (relais-agent menu, lancé
// par le ForceCommand de sshd) : Console, Scripts, Fichiers, Profils,
// Scan, Capture, Hub et Shell, servis par l'API locale du boîtier, à la
// charte du hub (style.go, vue.go). Interface texte en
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
	st      style
	langue  string
	version string         // de l'agent, dans l'en-tête
	dossier string         // état de l'agent
	id      local.Identite // ignorée par la socket, qui identifie elle-même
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

// boucle est le menu principal, jusqu'à « q » ou la fin de l'entrée.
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

// accueil rend le menu principal : état du hub, du réseau et des
// consoles, puis les entrées par groupe, avec leurs repères.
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

// etats rend les lignes Hub, Réseau et Console, avec les mots et les
// seuils de la page d'état du boîtier.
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

// etatHub rend la ligne d'état du hub.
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

// nom rend le nom du boîtier pour l'en-tête.
func (m *menu) nom() string {
	if n := m.svc.Hub().Nom; n != "" {
		return n
	}
	n, _ := os.Hostname()
	return n
}

// page efface l'écran et écrit l'en-tête et les lignes.
func (m *menu) page(titre string, lignes []string) {
	m.e.ecrire(ansiEffacer)
	m.e.ligne(m.entete(titre))
	m.e.ligne("")
	for _, l := range lignes {
		m.e.ligne(l)
	}
}

// saisir lit une ligne ; faux si abandonnée (Ctrl-C, Échap, fin).
func (m *menu) saisir(invite string) (string, bool) { return m.lire(invite, false) }

// saisirMasque lit une ligne sans l'afficher : un point par caractère.
func (m *menu) saisirMasque(invite string) (string, bool) { return m.lire(invite, true) }

// lire lit une ligne derrière son invite. Une invite trop longue pour
// l'écran passe au-dessus, sur ses lignes ; la saisie garde sa fin
// visible.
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

// signaler affiche un compte rendu précédé de sa pastille.
func (m *menu) signaler(titre string, t ton, texte string) {
	m.message(titre, m.st.pastille(t)+" "+texte)
}

// echec affiche une erreur, pastille rouge.
func (m *menu) echec(titre string, err any) {
	m.signaler(titre, tonErreur, i18n.T(m.langue, "menu.error", err))
}

// resultat affiche le succès ou l'erreur d'une action.
func (m *menu) resultat(titre string, err error, succes string) {
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.signaler(titre, tonOK, succes)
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
