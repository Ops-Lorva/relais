package passerelle

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// flux is a terminal stream multiplexed over a box's connection. It
// implements agentproto.Flux.
type flux struct {
	c     *connexion
	canal uint32

	accepte    chan struct{} // closed at flux.ouvert
	accepteUne sync.Once
	fini       chan struct{} // closed at the end of the stream, reason set before
	finiUne    sync.Once
	raison     string
	recu       chan []byte // frames received, never closed

	lecture sync.Mutex
	reste   []byte
}

var _ agentproto.Flux = (*flux)(nil)

// ouvrirFlux assigns a channel, sends flux.ouvrir and waits for
// flux.ouvert (or flux.ferme, which counts as a refusal).
func (c *connexion) ouvrirFlux(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	c.mu.Lock()
	if c.ferme {
		c.mu.Unlock()
		return nil, ErrHorsLigne
	}
	c.prochainCanal++
	f := &flux{
		c:       c,
		canal:   c.prochainCanal,
		accepte: make(chan struct{}),
		fini:    make(chan struct{}),
		recu:    make(chan []byte, fileFluxMax),
	}
	c.flux[f.canal] = f
	c.mu.Unlock()

	o.Canal = f.canal
	m, err := agentproto.Nouveau(agentproto.TFluxOuvrir, o)
	if err == nil {
		err = c.envoyer(m)
	}
	if err != nil {
		c.retirerFlux(f.canal)
		f.terminer("envoi impossible")
		return nil, err
	}

	delai := time.NewTimer(c.p.delaiEcriture)
	defer delai.Stop()
	select {
	case <-f.accepte:
		return f, nil
	case <-f.fini:
		select {
		case <-f.accepte: // accepted then already closed again: the data stays readable
			return f, nil
		default:
		}
		return nil, fmt.Errorf("passerelle: flux refusé : %s", f.raison)
	case <-ctx.Done():
		f.Close()
		return nil, ctx.Err()
	case <-delai.C:
		f.Close()
		return nil, fmt.Errorf("passerelle: flux %s : pas de réponse du boîtier", o.Port)
	}
}

func (f *flux) accepter() {
	f.accepteUne.Do(func() { close(f.accepte) })
}

// terminer marks the stream finished; returns true for the first call
// only.
func (f *flux) terminer(raison string) bool {
	premier := false
	f.finiUne.Do(func() {
		f.raison = raison
		close(f.fini)
		premier = true
	})
	return premier
}

func (f *flux) estFini() bool {
	select {
	case <-f.fini:
		return true
	default:
		return false
	}
}

// livrer is called by the connection's read loop: it never blocks. Queue
// full → the stream is closed for overflow.
func (f *flux) livrer(p []byte) {
	if f.estFini() || len(p) == 0 {
		return
	}
	select {
	case f.recu <- p:
	default:
		if f.terminer("débordement") {
			f.c.retirerFlux(f.canal)
			go f.envoyerFermer()
		}
	}
}

// Raison returns the reason for the end of the stream, empty while it is
// open.
func (f *flux) Raison() string {
	if !f.estFini() {
		return ""
	}
	return f.raison
}

// Read returns the data received from the box, then io.EOF once the
// stream is finished and the pending frames read.
func (f *flux) Read(b []byte) (int, error) {
	f.lecture.Lock()
	defer f.lecture.Unlock()
	if len(f.reste) == 0 {
		select {
		case f.reste = <-f.recu:
		case <-f.fini:
			select {
			case f.reste = <-f.recu:
			default:
				return 0, io.EOF
			}
		}
	}
	n := copy(b, f.reste)
	f.reste = f.reste[n:]
	return n, nil
}

func (f *flux) Write(b []byte) (int, error) {
	if f.estFini() {
		return 0, io.ErrClosedPipe
	}
	n := 0
	for n < len(b) {
		bout := b[n:min(len(b), n+tailleMaxTrame)]
		if err := f.c.ecrireTrame(f.canal, bout); err != nil {
			return n, err
		}
		n += len(bout)
	}
	return n, nil
}

func (f *flux) Taille(cols, lignes int) error {
	return f.envoyer(agentproto.TFluxTaille, agentproto.FluxTaille{Canal: f.canal, Cols: cols, Lignes: lignes})
}

func (f *flux) Break() error {
	return f.envoyer(agentproto.TFluxBreak, agentproto.FluxCanal{Canal: f.canal})
}

func (f *flux) envoyer(typ string, v any) error {
	if f.estFini() {
		return io.ErrClosedPipe
	}
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		return err
	}
	return f.c.envoyer(m)
}

// Close closes the stream and asks the box to close it. No effect on an
// already finished stream.
func (f *flux) Close() error {
	if f.terminer("fermé par le hub") {
		f.c.retirerFlux(f.canal)
		f.envoyerFermer()
	}
	return nil
}

func (f *flux) envoyerFermer() {
	m, err := agentproto.Nouveau(agentproto.TFluxFermer, agentproto.FluxCanal{Canal: f.canal})
	if err == nil {
		f.c.envoyer(m) // connection maybe already closed: nothing more to do
	}
}
