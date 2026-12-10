package scripts

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"golang.org/x/sys/unix"
)

// Output streams of a script.
const (
	fluxSortie = 1 // standard output: lines and @etape
	fluxErreur = 2 // error output
)

// description is what the executor receives from the agent to start a
// script: the verified archive, the executable, its arguments and its
// whole environment (secrets included, never written).
type description struct {
	ID         string   `json:"id"`
	Zip        []byte   `json:"zip"`
	Racine     string   `json:"racine"`
	Executable string   `json:"executable"`
	Args       []string `json:"args,omitempty"`
	Env        []string `json:"env"`

	// For the helper library, never sent to the executor.
	Connexion     string `json:"-"`
	Destination   string `json:"-"`
	UtilisateurID int64  `json:"-"`
}

// lanceur starts an execution: directly (tests) or through
// relais-script@<id>.service (decision 4). sortie receives the bytes
// read, per stream, in the order of each stream.
type lanceur interface {
	demarrer(d description, jeton string, reseau bool, sortie func(flux int, b []byte)) (processus, error)
}

// processus is a started execution.
type processus interface {
	// arreter: SIGTERM to the group, or SIGKILL if force.
	arreter(force bool)
	// attendre returns the script's code once its outputs are read.
	attendre() (int, error)
}

// --- Executor side: extraction and start of the script ---

// lancerScript extracts the script into dossier/script and starts it,
// current folder dossier, with d's environment alone, in its own process
// group.
func lancerScript(d description, dossier string, sortie func(flux int, b []byte)) (*processusLocal, error) {
	racine := filepath.Join(dossier, "script")
	if err := extraire(d.Zip, d.Racine, d.Executable, racine); err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(racine, filepath.FromSlash(d.Executable)), d.Args...)
	cmd.Dir = dossier
	cmd.Env = d.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	so, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	se, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &processusLocal{cmd: cmd}
	for flux, r := range map[int]io.Reader{fluxSortie: so, fluxErreur: se} {
		p.lectures.Add(1)
		go func() {
			defer p.lectures.Done()
			b := make([]byte, 4096)
			for {
				n, err := r.Read(b)
				if n > 0 {
					sortie(flux, b[:n])
				}
				if err != nil {
					return
				}
			}
		}()
	}
	return p, nil
}

type processusLocal struct {
	cmd      *exec.Cmd
	lectures sync.WaitGroup
}

func (p *processusLocal) arreter(force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	syscall.Kill(-p.cmd.Process.Pid, sig)
}

// attendre returns the exit code; killed by a signal: 128 + signal.
func (p *processusLocal) attendre() (int, error) {
	p.lectures.Wait()
	err := p.cmd.Wait()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if st, ok := ee.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal()), nil
		}
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}

// --- Direct launcher (tests) ---

// lanceurDirect starts the script in a subprocess of the agent, in
// dossier/<id> (0700): for the tests, in place of systemd.
type lanceurDirect struct{ dossier string }

func (l *lanceurDirect) demarrer(d description, _ string, _ bool, sortie func(int, []byte)) (processus, error) {
	if err := os.MkdirAll(l.dossier, 0o700); err != nil {
		return nil, err
	}
	dossier := filepath.Join(l.dossier, d.ID)
	if err := os.Mkdir(dossier, 0o700); err != nil {
		return nil, err
	}
	return lancerScript(d, dossier, sortie)
}

// --- Executor socket ---

// Frames of the CheminSocket socket, one JSON line each:
//
//	executor → agent   {"op":"executer","id":…,"jeton":…}
//	agent → executor   {"description":{…}} or {"erreur":"…"}
//	executor → agent   {"f":1,"d":"<base64>"}…, then {"fin":true,"code":N}
//
// and, for the helper library (relais-agent aide, frames of the aide
// package):
//
//	script → agent     {"op":"aide.<commande>","id":…,"jeton":…,"aide":{…}}
//	agent → script     {"d":"<base64>"}…, then {"fin":true,"code":N,"erreur":"…"},
//	                   or {"erreur":"…"} (token refused)
type trameSocket struct {
	Op          string        `json:"op,omitempty"`
	ID          string        `json:"id,omitempty"`
	Jeton       string        `json:"jeton,omitempty"`
	Aide        *aide.Requete `json:"aide,omitempty"`
	Description *description  `json:"description,omitempty"`
	Erreur      string        `json:"erreur,omitempty"`
	F           int           `json:"f,omitempty"`
	D           []byte        `json:"d,omitempty"`
	Fin         bool          `json:"fin,omitempty"`
	Code        int           `json:"code,omitempty"`
}

// attente is an execution started by systemd, waiting for its executor,
// then followed by it.
type attente struct {
	d      description
	jeton  string
	sortie func(int, []byte)

	prise    bool          // the executor introduced itself (only once)
	connecte chan struct{} // closed at the introduction
	fini     chan struct{} // closed at the end
	code     int
	err      error
}

// serveur serves CheminSocket: only admits relais-script's uid (uid) and
// the token of an execution waiting (executor), or in progress (helper
// library).
type serveur struct {
	uid int
	// aide serves the aide.* operations; nil: refused.
	aide *aide.Service
	// pair says whether process pid is in the unit of execution id; nil: not
	// checked (tests' launcher).
	pair func(pid int, id string) bool
	// fenetres: an execution opens the TFTP drop window of its device from
	// its start to its end; nil: none.
	fenetres *fenetres.Fenetres

	mu       sync.Mutex
	attentes map[string]*attente // by id
}

func nouveauServeur(uid int) *serveur {
	return &serveur{uid: uid, attentes: map[string]*attente{}}
}

// servir listens on chemin until the end of ctx. The socket is open to
// all (0666): the uid and the token do the sorting.
func (s *serveur) servir(ctx context.Context, chemin string) error {
	ln, err := net.Listen("unix", chemin)
	if err != nil {
		return err
	}
	if err := os.Chmod(chemin, 0o666); err != nil {
		ln.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.connexion(c)
		}
	}()
	return nil
}

func credPair(c net.Conn) (*unix.Ucred, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, errors.New("connexion non unix")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *unix.Ucred
	var cerr error
	if err := rc.Control(func(fd uintptr) { cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return nil, err
	}
	if cerr != nil {
		return nil, cerr
	}
	return cred, nil
}

func (s *serveur) connexion(c net.Conn) {
	defer c.Close()
	cred, err := credPair(c)
	if err != nil || int(cred.Uid) != s.uid {
		return
	}
	r := bufio.NewReaderSize(c, 64<<10)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var q trameSocket
	if err := lireTrame(r, &q); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	if strings.HasPrefix(q.Op, aide.PrefixeOp) {
		s.servirAide(c, r, q, int(cred.Pid))
		return
	}
	a := s.prendre(q)
	if a == nil {
		json.NewEncoder(c).Encode(trameSocket{Erreur: "jeton refusé"})
		return
	}
	resultat := func(code int, err error) {
		a.code, a.err = code, err
		close(a.fini)
	}
	if err := json.NewEncoder(c).Encode(trameSocket{Description: &a.d}); err != nil {
		resultat(0, err)
		return
	}
	for {
		var t trameSocket
		if err := lireTrame(r, &t); err != nil {
			resultat(0, fmt.Errorf("exécuteur perdu : %w", err))
			return
		}
		switch {
		case t.Fin:
			resultat(t.Code, nil)
			return
		case t.F == fluxSortie || t.F == fluxErreur:
			a.sortie(t.F, t.D)
		}
	}
}

// lireTrame reads a JSON line (16 MiB at most: the description carries
// the archive).
func lireTrame(r *bufio.Reader, v any) error {
	var b []byte
	for {
		l, estPrefixe, err := r.ReadLine()
		if err != nil {
			return err
		}
		b = append(b, l...)
		if len(b) > 32<<20 {
			return errors.New("trame trop longue")
		}
		if !estPrefixe {
			return json.Unmarshal(b, v)
		}
	}
}

// prendre returns the waiting execution of q (id and token), only once.
func (s *serveur) prendre(q trameSocket) *attente {
	if q.Op != "executer" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.attentes[q.ID]
	if a == nil || a.prise || subtle.ConstantTimeCompare([]byte(a.jeton), []byte(q.Jeton)) != 1 {
		return nil
	}
	a.prise = true
	close(a.connecte)
	return a
}

// servirAide serves an operation of the helper library. The execution's
// token is valid for all its operations, while it runs: the script calls
// it as many times as needed. It does not leave the unit: the calling
// process must be in relais-script@<id>.service (cgroup, checked by
// pair), which closes the door to another execution that would read this
// one's environment (same relais-script uid).
func (s *serveur) servirAide(c net.Conn, r *bufio.Reader, q trameSocket, pid int) {
	a := s.enCours(q.ID, q.Jeton)
	if a == nil || q.Aide == nil || s.aide == nil || (s.pair != nil && !s.pair(pid, a.d.ID)) {
		json.NewEncoder(c).Encode(trameSocket{Erreur: "jeton refusé ou exécution finie"})
		return
	}
	x := aide.Execution{ID: a.d.ID, Connexion: a.d.Connexion, Destination: a.d.Destination, UtilisateurID: a.d.UtilisateurID}
	s.aide.Servir(x, strings.TrimPrefix(q.Op, aide.PrefixeOp), *q.Aide, r, c)
}

// enCours finds by its token the execution whose executor has introduced
// itself and which is not finished; id, if given, must be its own.
func (s *serveur) enCours(id, jeton string) *attente {
	s.mu.Lock()
	defer s.mu.Unlock()
	var trouvee *attente
	for _, a := range s.attentes {
		if subtle.ConstantTimeCompare([]byte(a.jeton), []byte(jeton)) == 1 {
			trouvee = a
		}
	}
	if trouvee == nil || !trouvee.prise || (id != "" && id != trouvee.d.ID) {
		return nil
	}
	select {
	case <-trouvee.fini:
		return nil
	default:
	}
	return trouvee
}

// dansUnite says whether process pid runs in the unit of execution id.
func dansUnite(pid int, id string) bool {
	return dansUniteDe(fmt.Sprintf("/proc/%d/cgroup", pid), id)
}

// dansUniteDe reads a process's cgroup file: the unit of execution id
// must be an element of its path.
func dansUniteDe(chemin, id string) bool {
	b, err := os.ReadFile(chemin)
	if err != nil {
		return false
	}
	unites := []string{fmt.Sprintf(uniteScript, id), fmt.Sprintf(uniteScriptReseau, id)}
	for _, l := range strings.Split(string(b), "\n") {
		// hierarchy:controllers:path
		champs := strings.SplitN(l, ":", 3)
		if len(champs) != 3 {
			continue
		}
		for _, e := range strings.Split(champs[2], "/") {
			if slices.Contains(unites, e) {
				return true
			}
		}
	}
	return false
}

func (s *serveur) attendre(d description, jeton string, sortie func(int, []byte)) *attente {
	a := &attente{d: d, jeton: jeton, sortie: sortie, connecte: make(chan struct{}), fini: make(chan struct{})}
	s.mu.Lock()
	s.attentes[d.ID] = a
	s.mu.Unlock()
	s.fenetres.Ouvrir(d.ID, d.Connexion, time.Now())
	return a
}

// oublier removes execution id: its token no longer opens anything, its
// helper session is closed.
func (s *serveur) oublier(id string) {
	s.mu.Lock()
	delete(s.attentes, id)
	s.mu.Unlock()
	s.fenetres.Fermer(id)
	if s.aide != nil {
		s.aide.Fermer(id)
	}
}

// --- systemd launcher ---

// Unit templates: relais-script-reseau@ adds CAP_NET_RAW for the
// "besoin: reseau" scripts.
const (
	uniteScript       = "relais-script@%s.service"
	uniteScriptReseau = "relais-script-reseau@%s.service"
)

// delaiExecuteur: an executor that did not introduce itself in time is
// abandoned (start impossible).
var delaiExecuteur = 30 * time.Second

// lanceurSystemd starts relais-script@<id>.service (polkit: start and
// stop only), after dropping the execution's token into jetons/<id>.jeton
// (LoadCredential).
type lanceurSystemd struct {
	jetons    string
	srv       *serveur
	systemctl func(args ...string) error
}

func systemctl(args ...string) error {
	ctx, fin := context.WithTimeout(context.Background(), 30*time.Second)
	defer fin()
	b, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s : %v : %s", strings.Join(args, " "), err, strings.TrimSpace(string(b)))
	}
	return nil
}

func (l *lanceurSystemd) demarrer(d description, jeton string, reseau bool, sortie func(int, []byte)) (processus, error) {
	if err := os.MkdirAll(l.jetons, 0o700); err != nil {
		return nil, err
	}
	chemin := filepath.Join(l.jetons, d.ID+".jeton")
	if err := agentclient.EcrireFichier(chemin, []byte(jeton)); err != nil {
		return nil, err
	}
	unite := fmt.Sprintf(uniteScript, d.ID)
	if reseau {
		unite = fmt.Sprintf(uniteScriptReseau, d.ID)
	}
	a := l.srv.attendre(d, jeton, sortie)
	p := &processusSystemd{l: l, a: a, unite: unite, chemin: chemin}
	if err := l.systemctl("start", unite); err != nil {
		p.finir()
		return nil, err
	}
	return p, nil
}

type processusSystemd struct {
	l      *lanceurSystemd
	a      *attente
	unite  string
	chemin string
}

// arreter: systemd sends SIGTERM to the group then SIGKILL at
// TimeoutStopSec.
func (p *processusSystemd) arreter(force bool) {
	if err := p.l.systemctl("stop", "--no-block", p.unite); err != nil {
		log.Printf("scripts : %v", err)
	}
}

func (p *processusSystemd) attendre() (int, error) {
	defer p.finir()
	select {
	case <-p.a.connecte:
	case <-p.a.fini:
	case <-time.After(delaiExecuteur):
		p.arreter(true)
		return 0, errors.New("exécuteur jamais présenté")
	}
	<-p.a.fini
	return p.a.code, p.a.err
}

// finir forgets the waiting entry and empties the token (file kept, never
// deleted: an empty token no longer opens anything).
func (p *processusSystemd) finir() {
	p.l.srv.oublier(p.a.d.ID)
	agentclient.EcrireFichier(p.chemin, nil)
}

// --- Executor: "relais-agent executer <id>" ---

// executer reaches the agent through socket with jeton, receives the
// description of execution id, starts the script in dossier and relays
// its outputs.
func executer(ctx context.Context, socket, id, jeton, dossier string) error {
	var dl net.Dialer
	c, err := dl.DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := json.NewEncoder(c).Encode(trameSocket{Op: "executer", ID: id, Jeton: jeton}); err != nil {
		return err
	}
	var rep trameSocket
	if err := lireTrame(bufio.NewReaderSize(c, 64<<10), &rep); err != nil {
		return err
	}
	if rep.Erreur != "" || rep.Description == nil {
		return fmt.Errorf("executer : %s", rep.Erreur)
	}
	var mu sync.Mutex
	enc := json.NewEncoder(c)
	envoyer := func(t trameSocket) {
		mu.Lock()
		defer mu.Unlock()
		enc.Encode(t)
	}
	p, err := lancerScript(*rep.Description, dossier, func(f int, b []byte) { envoyer(trameSocket{F: f, D: b}) })
	rep.Description = nil
	if err != nil {
		envoyer(trameSocket{F: fluxErreur, D: []byte(err.Error() + "\n")})
		envoyer(trameSocket{Fin: true, Code: 127})
		return err
	}
	fini := make(chan struct{})
	defer close(fini)
	go func() {
		select {
		case <-ctx.Done():
			p.arreter(false)
		case <-fini:
		}
	}()
	code, err := p.attendre()
	envoyer(trameSocket{Fin: true, Code: code})
	return err
}

// jetonAleatoire returns 32 random bytes in hexadecimal.
func jetonAleatoire() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
