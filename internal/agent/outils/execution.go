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

// Flux lance une commande longue dont la sortie standard arrive ligne à
// ligne. Arguments séparés, jamais de shell ; remplacé par un faux en test.
type Flux interface {
	Demarrer(ctx context.Context, sortie func(ligne string), nom string, args ...string) (Processus, error)
}

// Processus est une commande lancée par Flux.
type Processus interface {
	// Interrompre demande un arrêt propre (SIGINT) : dumpcap ferme son
	// fichier, nmap rend ce qu'il a trouvé.
	Interrompre() error
	// Attendre rend la fin de la commande, toutes les lignes remises.
	Attendre() error
}

// delaiArret : après SIGINT, la commande est tuée passé ce délai.
const delaiArret = 5 * time.Second

// fluxDe rend le Flux à utiliser avec x : x lui-même s'il en est un, des
// processus réels pour l'exécuteur du système, sinon une adaptation de
// x.Lancer (sortie remise d'un bloc à la fin).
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

// fluxSysteme lance réellement les commandes.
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

// Interrompre envoie SIGINT, puis tue la commande si elle n'a pas fini
// dans les delaiArret.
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

// limite garde les 4 derniers Kio de la sortie d'erreur.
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

// lireLignes remet chaque ligne de r, sans fin de ligne ni retour chariot.
func lireLignes(r io.Reader, sortie func(string)) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	for s.Scan() {
		sortie(strings.TrimRight(s.Text(), "\r"))
	}
	// Ligne trop longue : le reste est lu sans être remis, pour ne
	// jamais bloquer la commande.
	io.Copy(io.Discard, r)
}

// fluxLancer adapte un Executeur simple : la sortie arrive à la fin,
// Interrompre annule le contexte.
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

// tache est un outil lancé : ses lignes, son résultat, ses abonnés.
type tache struct {
	mu      sync.Mutex
	r       Resultat
	signal  chan struct{} // fermé à chaque ligne et à la fin
	arreter func() error
}

// maxLignes borne la mémoire d'une tâche ; au-delà, les lignes sont
// comptées mais pas gardées.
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

// finir clôt la tâche ; modifier complète le résultat avant les abonnés.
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

// suivre rend toutes les lignes depuis la première, puis les suivantes ;
// le canal se ferme à la fin de la tâche.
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

// lancer démarre nom args en tâche de fond pour t ; chaque ligne passe par
// ligne (nil : gardée telle quelle), fin est appelée une fois la commande
// terminée. Le contexte de l'appel ne sert qu'au lancement : la tâche vit
// jusqu'à sa fin ou jusqu'à Arreter.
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
