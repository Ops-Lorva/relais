package outils

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

// Flux runs a long command whose standard output arrives line by line.
// Separate arguments, never a shell; replaced by a fake in tests.
type Flux interface {
	Demarrer(ctx context.Context, sortie func(ligne string), nom string, args ...string) (Processus, error)
}

// Processus is a command started by Flux.
type Processus interface {
	// Interrompre requests a clean stop (SIGINT): dumpcap closes its file,
	// nmap returns what it found.
	Interrompre() error
	// Attendre returns the end of the command, all lines delivered.
	Attendre() error
}

// delaiArret: after SIGINT, the command is killed after this delay.
const delaiArret = 5 * time.Second

// fluxDe returns the Flux to use with x: x itself if it is one, real
// processes for the system executor, otherwise an adaptation of x.Lancer
// (output delivered in one block at the end).
func fluxDe(x systeme.Executeur) Flux {
	switch v := x.(type) {
	case Flux:
		return v
	case systeme.ExecuteurSysteme, *systeme.ExecuteurSysteme, nil:
		return fluxSysteme{}
	default:
		return fluxLancer{x}
	}
}

// fluxSysteme really runs the commands.
type fluxSysteme struct{}

func (fluxSysteme) Demarrer(ctx context.Context, sortie func(string), nom string, args ...string) (Processus, error) {
	cmd := exec.CommandContext(ctx, nom, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = delaiArret
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &processusSysteme{cmd: cmd, lu: make(chan struct{}), fini: make(chan struct{})}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		defer close(p.lu)
		lireLignes(stdout, sortie)
	}()
	return p, nil
}

type processusSysteme struct {
	cmd      *exec.Cmd
	stderr   limite
	lu, fini chan struct{}
}

// Interrompre sends SIGINT, then kills the command if it has not finished
// within delaiArret.
func (p *processusSysteme) Interrompre() error {
	go func() {
		select {
		case <-p.fini:
		case <-time.After(delaiArret):
			p.cmd.Process.Kill()
		}
	}()
	return p.cmd.Process.Signal(os.Interrupt)
}

func (p *processusSysteme) Attendre() error {
	defer close(p.fini)
	<-p.lu
	err := p.cmd.Wait()
	if err != nil {
		if msg := strings.TrimSpace(p.stderr.String()); msg != "" {
			return fmt.Errorf("%s : %w : %s", p.cmd.Path, err, msg)
		}
		return fmt.Errorf("%s : %w", p.cmd.Path, err)
	}
	return nil
}

// limite keeps the last 4 KiB of the error output.
type limite struct {
	mu sync.Mutex
	b  []byte
}

func (l *limite) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	if len(l.b) > 4096 {
		l.b = l.b[len(l.b)-4096:]
	}
	return len(p), nil
}

func (l *limite) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

// lireLignes delivers each line of r, without line ending or carriage
// return.
func lireLignes(r io.Reader, sortie func(string)) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	for s.Scan() {
		sortie(strings.TrimRight(s.Text(), "\r"))
	}
	// Line too long: the rest is read without being delivered, so as never
	// to block the command.
	io.Copy(io.Discard, r)
}

// fluxLancer adapts a simple Executeur: the output arrives at the end,
// Interrompre cancels the context.
type fluxLancer struct{ x systeme.Executeur }

func (f fluxLancer) Demarrer(ctx context.Context, sortie func(string), nom string, args ...string) (Processus, error) {
	ctx, annuler := context.WithCancel(ctx)
	p := &processusLancer{annuler: annuler, fin: make(chan struct{})}
	go func() {
		defer close(p.fin)
		b, err := f.x.Lancer(ctx, nom, args...)
		lireLignes(bytes.NewReader(b), sortie)
		p.err = err
	}()
	return p, nil
}

type processusLancer struct {
	annuler context.CancelFunc
	fin     chan struct{}
	err     error
}

func (p *processusLancer) Interrompre() error { p.annuler(); return nil }
func (p *processusLancer) Attendre() error    { <-p.fin; return p.err }

// tache is a started tool: its lines, its result, its subscribers.
type tache struct {
	mu      sync.Mutex
	r       Resultat
	signal  chan struct{} // closed at each line and at the end
	arreter func() error
}

// maxLignes bounds a task's memory; beyond it, lines are counted but not
// kept.
const maxLignes = 5000

func nouvelleTache(id, typ string, debut time.Time) *tache {
	return &tache{r: Resultat{ID: id, Type: typ, Debut: debut.Unix()}, signal: make(chan struct{})}
}

func (t *tache) prevenir() {
	close(t.signal)
	t.signal = make(chan struct{})
}

func (t *tache) ajouter(l string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.r.Lignes) < maxLignes {
		t.r.Lignes = append(t.r.Lignes, l)
		t.prevenir()
	}
}

// finir closes the task; modifier completes the result before the
// subscribers.
func (t *tache) finir(fin time.Time, err error, modifier func(*Resultat)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if modifier != nil {
		modifier(&t.r)
	}
	if err != nil && t.r.Erreur == "" {
		t.r.Erreur = err.Error()
	}
	t.r.Fin = fin.Unix()
	if t.r.Fin <= 0 {
		t.r.Fin = 1
	}
	t.prevenir()
}

func (t *tache) resultat() Resultat {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.r
	r.Lignes = append([]string(nil), t.r.Lignes...)
	r.Hotes = append([]Hote(nil), t.r.Hotes...)
	return r
}

// suivre returns all lines from the first one, then the following ones;
// the channel closes at the end of the task.
func (t *tache) suivre() <-chan string {
	c := make(chan string, 16)
	go func() {
		defer close(c)
		for i := 0; ; {
			t.mu.Lock()
			lignes := t.r.Lignes[i:]
			fini := t.r.Fin != 0
			signal := t.signal
			t.mu.Unlock()
			for _, l := range lignes {
				c <- l
			}
			i += len(lignes)
			if len(lignes) > 0 {
				continue
			}
			if fini {
				return
			}
			<-signal
		}
	}()
	return c
}

// lancer starts nom args in the background for t; each line goes through
// ligne (nil: kept as is), fin is called once the command has finished.
// The call's context only serves for the start: the task lives until its
// end or until Arreter.
func (o *lanceur) lancer(ctx context.Context, t *tache, ligne func(string), fin func(error), nom string, args ...string) error {
	if ligne == nil {
		ligne = t.ajouter
	}
	p, err := o.flux.Demarrer(context.WithoutCancel(ctx), ligne, nom, args...)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.arreter = p.Interrompre
	t.mu.Unlock()
	go func() { fin(p.Attendre()) }()
	return nil
}
