package aide

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
)

// Masque replaces a secret in what the agent returns to the script (same
// value as scripts.Masque).
const Masque = "●●●●"

// MotifInvite is the prompt expected by default (ERE).
const MotifInvite = `[>#] *$`

// The agent's timeouts; variables for the tests.
var (
	// delaiConnexion bounds the opening of an SSH or telnet session.
	delaiConnexion = 15 * time.Second
	// delaiLogin bounds each step of the identification.
	delaiLogin = 30 * time.Second
)

// ErrIdentifiantRefuse: the device refuses the credential (docs/en/scripts.md).
var ErrIdentifiantRefuse = errors.New("identifiant refusé par l'équipement")

// Execution is the execution an operation comes from, found by the agent
// from its token.
type Execution struct {
	ID            string
	Connexion     string // "console:<port>", "ssh:<adresse>", "telnet:<adresse>" or ""
	Destination   string // of the dropped files
	UtilisateurID int64
}

// Console is a seat at the keyboard in a port's room (agent.Place);
// Break optional.
type Console interface {
	io.ReadWriteCloser
	PrendreLaMain() error
}

// Composants are what the service needs.
type Composants struct {
	// Dossier is the agent's state: known_hosts, pending drops.
	Dossier string
	// Console lets the execution into the port's room (recorded local
	// session); nil: no console.
	Console func(port string, utilisateurID int64, identifiant string) (Console, error)
	// Fenetres receives the address that relais_ip_vers gives: the device's,
	// from which a TFTP drop is then expected; nil: nothing.
	Fenetres *fenetres.Fenetres
}

// Service holds the scripts' sessions to the devices, one per execution,
// and their drops.
type Service struct {
	c Composants

	mu       sync.Mutex
	sessions map[string]*session // per execution
	hub      hub
	depots   sync.Mutex // one drop at the hub at a time
}

// Nouveau returns the service.
func Nouveau(c Composants) *Service {
	return &Service{c: c, sessions: map[string]*session{}}
}

// Fermer closes the session of execution id (end of the execution).
func (s *Service) Fermer(id string) {
	s.mu.Lock()
	se := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if se != nil {
		se.fermer()
	}
}

// echec is an end of operation with a non-zero code.
type echec struct {
	code int
	err  error
}

func (e *echec) Error() string { return e.err.Error() }

func echecf(code int, format string, a ...any) error {
	return &echec{code, fmt.Errorf(format, a...)}
}

// Servir handles x's aide.<cmd> operation, already admitted: reads the
// rest of the request from r (deposer), writes the output and the end to
// w.
func (s *Service) Servir(x Execution, cmd string, q Requete, r *bufio.Reader, w io.Writer) {
	var mu sync.Mutex
	enc := json.NewEncoder(w)
	ecrire := func(t Trame) {
		mu.Lock()
		defer mu.Unlock()
		enc.Encode(t)
	}
	sortie := func(l string) { ecrire(Trame{D: []byte(l)}) }
	note, err := s.traiter(x, cmd, q, r, sortie)
	q.Secret, q.Identite = "", nil
	fin := Trame{Fin: true, Erreur: note}
	if err != nil {
		var e *echec
		fin.Code, fin.Erreur = CodeEchec, err.Error()
		if errors.As(err, &e) {
			fin.Code = e.code
		}
	}
	ecrire(fin)
}

// traiter returns a note (code 0) or the operation's error.
func (s *Service) traiter(x Execution, cmd string, q Requete, r *bufio.Reader, sortie func(string)) (string, error) {
	arg := func(i int) string {
		if i < len(q.Args) {
			return q.Args[i]
		}
		return ""
	}
	switch cmd {
	case "connect":
		return "", s.connecter(x, arg(0), q.Identite)
	case "deposer":
		return s.deposer(x, arg(0), q.Type, q.Taille, r)
	case "ip-vers":
		ip, equipement, err := ipVers(arg(0))
		if err != nil {
			return "", err
		}
		s.c.Fenetres.Ajouter(x.ID, equipement)
		sortie(ip + "\n")
		return "", nil
	case "fin":
		s.Fermer(x.ID)
		return "", nil
	case "envoyer", "envoyer-secret", "attendre-invite", "console-login", "break":
	default:
		return "", echecf(CodeUsage, "commande %q inconnue", cmd)
	}
	s.mu.Lock()
	se := s.sessions[x.ID]
	s.mu.Unlock()
	if se == nil {
		return "", errors.New("pas de session : relais_connect d'abord")
	}
	se.cmd.Lock()
	defer se.cmd.Unlock()
	switch cmd {
	case "envoyer":
		if len(q.Args) != 1 || strings.ContainsAny(arg(0), "\r\n") {
			return "", echecf(CodeUsage, "envoyer LIGNE")
		}
		return "", se.envoyer(arg(0))
	case "envoyer-secret":
		if strings.ContainsAny(q.Secret, "\r\n") {
			return "", echecf(CodeUsage, "envoyer-secret : une seule ligne")
		}
		return "", se.envoyerSecret(q.Secret)
	case "attendre-invite":
		motif := arg(0)
		if motif == "" {
			motif = MotifInvite
		}
		re, err := regexp.Compile(motif)
		if err != nil {
			return "", echecf(CodeUsage, "motif %q invalide : %v", motif, err)
		}
		delai := DelaiDefaut
		if len(q.Args) >= 2 {
			if delai, err = strconv.Atoi(arg(1)); err != nil || delai <= 0 || delai > 4*3600 {
				return "", echecf(CodeUsage, "délai %q invalide", arg(1))
			}
		}
		return "", se.attendre(re, time.Duration(delai)*time.Second, sortie)
	case "console-login":
		if se.nature != "console" {
			return "", errors.New("console-login : la connexion n'est pas une console")
		}
		return "", se.login(q.Identite, delaiLogin)
	default: // break
		return "", se.casser()
	}
}

// connecter opens x's session to its connection; with id, identifies
// itself.
func (s *Service) connecter(x Execution, id string, ident map[string]string) error {
	s.mu.Lock()
	deja := s.sessions[x.ID] != nil
	s.mu.Unlock()
	if deja {
		return errors.New("session déjà ouverte (relais_fin d'abord)")
	}
	nature, adresse, _ := strings.Cut(x.Connexion, ":")
	if adresse == "" {
		return errors.New("aucune connexion choisie pour cette exécution")
	}
	var se *session
	var err error
	switch nature {
	case "console":
		if s.c.Console == nil {
			return errors.New("console indisponible")
		}
		var c Console
		if c, err = s.c.Console(adresse, x.UtilisateurID, "script:"+x.ID); err != nil {
			return fmt.Errorf("console %s : %w", adresse, err)
		}
		if err = c.PrendreLaMain(); err != nil {
			c.Close()
			return fmt.Errorf("console %s : %w", adresse, err)
		}
		se = nouvelleSession("console", c)
	case "ssh":
		if id == "" {
			return errors.New("SSH : identifiant requis (relais_connect ID)")
		}
		se, err = ouvrirSSH(adresse, ident, s.knownHosts(), delaiConnexion)
	case "telnet":
		se, err = ouvrirTelnet(adresse, delaiConnexion)
	default:
		return fmt.Errorf("connexion %q inconnue", x.Connexion)
	}
	if err != nil {
		return err
	}
	if id != "" {
		if err := se.login(ident, delaiLogin); err != nil {
			se.fermer()
			return err
		}
	}
	s.mu.Lock()
	if s.sessions[x.ID] != nil {
		s.mu.Unlock()
		se.fermer()
		return errors.New("session déjà ouverte (relais_fin d'abord)")
	}
	s.sessions[x.ID] = se
	s.mu.Unlock()
	return nil
}

// knownHosts is the box's known_hosts, in its state.
func (s *Service) knownHosts() string { return filepath.Join(s.c.Dossier, "known_hosts") }

// ipVers returns the local address through which the box reaches adresse
// (no packet is sent).
func ipVers(adresse string) (string, netip.Addr, error) {
	hote := strings.Trim(adresse, "[]")
	if hote == "" || strings.ContainsAny(hote, " /\t") {
		return "", netip.Addr{}, echecf(CodeUsage, "ip-vers : adresse %q invalide", adresse)
	}
	c, err := net.Dial("udp", net.JoinHostPort(hote, "69"))
	if err != nil {
		return "", netip.Addr{}, fmt.Errorf("ip-vers %s : %w", adresse, err)
	}
	defer c.Close()
	a, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok {
		return "", netip.Addr{}, fmt.Errorf("ip-vers %s : adresse locale inconnue", adresse)
	}
	var equipement netip.Addr
	if r, ok := c.RemoteAddr().(*net.UDPAddr); ok {
		equipement = r.AddrPort().Addr().Unmap()
	}
	return a.IP.String(), equipement, nil
}

// journaliser logs an error of the service without a secret.
func journaliser(format string, a ...any) { log.Printf("aide : "+format, a...) }

// hub is the /agent/v1 base and the box token, for the drops.
type hub struct {
	client *http.Client
	url    func() string
	jeton  string
}
