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
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"golang.org/x/sys/unix"
)

// Flux de sortie d'un script.
const (
	fluxSortie = 1 // sortie standard : lignes et @etape
	fluxErreur = 2 // sortie d'erreur
)

// description est ce que l'exécuteur reçoit de l'agent pour lancer un
// script : l'archive vérifiée, l'exécutable, ses arguments et tout son
// environnement (secrets compris, jamais écrits).
type description struct {
	ID         string   `json:"id"`
	Zip        []byte   `json:"zip"`
	Racine     string   `json:"racine"`
	Executable string   `json:"executable"`
	Args       []string `json:"args,omitempty"`
	Env        []string `json:"env"`
}

// lanceur démarre une exécution : directement (tests) ou par
// relais-script@<id>.service (décision 4). sortie reçoit les octets lus,
// par flux, dans l'ordre de chaque flux.
type lanceur interface {
	demarrer(d description, jeton string, reseau bool, sortie func(flux int, b []byte)) (processus, error)
}

// processus est une exécution démarrée.
type processus interface {
	// arreter : SIGTERM au groupe, ou SIGKILL si force.
	arreter(force bool)
	// attendre rend le code du script une fois ses sorties lues.
	attendre() (int, error)
}

// --- Côté exécuteur : extraction et lancement du script ---

// lancerScript extrait le script dans dossier/script et le lance, dossier
// courant dossier, avec l'environnement de d seul, dans son propre groupe
// de processus.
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

// attendre rend le code de sortie ; tué par un signal : 128 + signal.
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

// --- Lanceur direct (tests) ---

// lanceurDirect lance le script dans un sous-processus de l'agent, dans
// dossier/<id> (0700) : pour les tests, à la place de systemd.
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

// --- Socket de l'exécuteur ---

// Trames de la socket CheminSocket, une ligne JSON chacune :
//
//	exécuteur → agent  {"op":"executer","id":…,"jeton":…}
//	agent → exécuteur  {"description":{…}} ou {"erreur":"…"}
//	exécuteur → agent  {"f":1,"d":"<base64>"}…, puis {"fin":true,"code":N}
type trameSocket struct {
	Op          string       `json:"op,omitempty"`
	ID          string       `json:"id,omitempty"`
	Jeton       string       `json:"jeton,omitempty"`
	Description *description `json:"description,omitempty"`
	Erreur      string       `json:"erreur,omitempty"`
	F           int          `json:"f,omitempty"`
	D           []byte       `json:"d,omitempty"`
	Fin         bool         `json:"fin,omitempty"`
	Code        int          `json:"code,omitempty"`
}

// attente est une exécution démarrée par systemd, en attente de son
// exécuteur, puis suivie par lui.
type attente struct {
	d      description
	jeton  string
	sortie func(int, []byte)

	prise    bool          // l'exécuteur s'est présenté (une seule fois)
	connecte chan struct{} // fermé à la présentation
	fini     chan struct{} // fermé à la fin
	code     int
	err      error
}

// serveur sert CheminSocket : n'admet que l'uid de relais-script (uid)
// et le jeton d'une exécution en attente.
type serveur struct {
	uid int

	mu       sync.Mutex
	attentes map[string]*attente // par id
}

func nouveauServeur(uid int) *serveur {
	return &serveur{uid: uid, attentes: map[string]*attente{}}
}

// servir écoute chemin jusqu'à la fin de ctx. La socket est ouverte à
// tous (0666) : l'uid et le jeton font le tri.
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

func uidPair(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return -1, errors.New("connexion non unix")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	var cerr error
	if err := rc.Control(func(fd uintptr) { cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return -1, err
	}
	if cerr != nil {
		return -1, cerr
	}
	return int(cred.Uid), nil
}

func (s *serveur) connexion(c net.Conn) {
	defer c.Close()
	if uid, err := uidPair(c); err != nil || uid != s.uid {
		return
	}
	r := bufio.NewReaderSize(c, 64<<10)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var q trameSocket
	if err := lireTrame(r, &q); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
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

// lireTrame lit une ligne JSON (16 Mio au plus : la description porte
// l'archive).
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

// prendre rend l'exécution en attente de q (id et jeton), une seule fois.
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

func (s *serveur) attendre(d description, jeton string, sortie func(int, []byte)) *attente {
	a := &attente{d: d, jeton: jeton, sortie: sortie, connecte: make(chan struct{}), fini: make(chan struct{})}
	s.mu.Lock()
	s.attentes[d.ID] = a
	s.mu.Unlock()
	return a
}

func (s *serveur) oublier(id string) {
	s.mu.Lock()
	delete(s.attentes, id)
	s.mu.Unlock()
}

// --- Lanceur systemd ---

// Gabarits des unités : relais-script-reseau@ ajoute CAP_NET_RAW pour les
// scripts « besoin: reseau ».
const (
	uniteScript       = "relais-script@%s.service"
	uniteScriptReseau = "relais-script-reseau@%s.service"
)

// delaiExecuteur : l'exécuteur qui ne s'est pas présenté à temps est
// abandonné (lancement impossible).
var delaiExecuteur = 30 * time.Second

// lanceurSystemd démarre relais-script@<id>.service (polkit : start et
// stop seulement), après avoir déposé le jeton de l'exécution dans
// jetons/<id>.jeton (LoadCredential).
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

// arreter : systemd envoie SIGTERM au groupe puis SIGKILL à TimeoutStopSec.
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

// finir oublie l'attente et vide le jeton (fichier gardé, jamais
// supprimé : un jeton vide n'ouvre plus rien).
func (p *processusSystemd) finir() {
	p.l.srv.oublier(p.a.d.ID)
	agentclient.EcrireFichier(p.chemin, nil)
}

// --- Exécuteur : « relais-agent executer <id> » ---

// executer joint l'agent par socket avec jeton, reçoit la description de
// l'exécution id, lance le script dans dossier et relaie ses sorties.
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

// jetonAleatoire rend 32 octets aléatoires en hexadécimal.
func jetonAleatoire() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
