package agent

import (
	"errors"
	"io"
	"log"
	"slices"
	"sync"
)

// ErrSansClavier: the seat does not have the keyboard (keystroke or Break
// refused).
var ErrSansClavier = errors.New("clavier tenu par un autre")

// tamponPlace bounds the output kept for a seat that does not read:
// beyond it, the oldest is lost, so that nobody blocks the room.
const tamponPlace = 1 << 20

// Salle shares a port's console between the hub and the local web page:
// the serial line is opened once, everyone sees the output, a single
// holder of the keyboard at a time. The first to arrive has the keyboard;
// a local seat takes it and gives it back explicitly; the hub, which has
// no message to take it, receives it when it is given back or free.
type Salle struct {
	port        string
	ouvrir      func() (io.ReadWriteCloser, error)
	enregistrer bool
	dossier     string // state folder; empty: nothing recorded

	mu      sync.Mutex
	ligne   io.ReadWriteCloser
	places  []*Place // in order of arrival
	clavier *Place

	ecriture sync.Mutex // one keystroke at a time on the line
}

// NouvelleSalle returns the port's room; ouvrir opens the serial line;
// enregistrer keeps the local sessions as asciicast v2 (sessions/).
func NouvelleSalle(port string, ouvrir func() (io.ReadWriteCloser, error), enregistrer bool) *Salle {
	return &Salle{port: port, ouvrir: ouvrir, enregistrer: enregistrer}
}

// entrer lets a seat in: the hub's (only one at a time) or that of a
// technician of the box. The line is opened for the first one.
func (s *Salle) entrer(hub bool, utilisateurID int64, identifiant string, cols, lignes int) (*Place, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hub && slices.ContainsFunc(s.places, func(p *Place) bool { return p.hub }) {
		return nil, ErrPortOccupe
	}
	if s.ligne == nil {
		l, err := s.ouvrir()
		if err != nil {
			return nil, err
		}
		s.ligne = l
		go s.lire(l)
	}
	p := &Place{s: s, hub: hub}
	p.cond = sync.NewCond(&p.mu)
	if !hub && s.enregistrer && s.dossier != "" {
		e, err := nouvelEnregistrementLocal(s.dossier, s.port, utilisateurID, identifiant, cols, lignes)
		if err != nil {
			log.Printf("enregistrement de la session locale sur %s : %v", s.port, err)
		}
		p.enr = e
	}
	s.places = append(s.places, p)
	if s.clavier == nil {
		s.clavier = p
	}
	return p, nil
}

// lire distributes the line's output to each seat, until its error.
func (s *Salle) lire(l io.ReadWriteCloser) {
	b := make([]byte, 4096)
	for {
		n, err := l.Read(b)
		s.mu.Lock()
		if s.ligne != l {
			// Closed by the departure of the last one: nothing to report.
			s.mu.Unlock()
			return
		}
		if n > 0 {
			for _, p := range s.places {
				p.recevoir(b[:n])
			}
		}
		if err == nil {
			s.mu.Unlock()
			continue
		}
		places := s.places
		s.places, s.clavier, s.ligne = nil, nil, nil
		s.mu.Unlock()
		for _, p := range places {
			p.terminer(err)
		}
		l.Close()
		return
	}
}

// suivant returns the oldest seat other than p, or nil; s.mu held.
func (s *Salle) suivant(p *Place) *Place {
	for _, q := range s.places {
		if q != p {
			return q
		}
	}
	return nil
}

// Place is a person's presence in a room: a terminal that satisfies
// local.Terminal.
type Place struct {
	s   *Salle
	hub bool
	enr *enregistrementLocal

	mu     sync.Mutex
	cond   *sync.Cond
	tampon []byte
	err    error // end of the line
	fermee bool
}

// recevoir appends an output from the line; s.mu held.
func (p *Place) recevoir(b []byte) {
	p.mu.Lock()
	p.tampon = append(p.tampon, b...)
	if trop := len(p.tampon) - tamponPlace; trop > 0 {
		p.tampon = p.tampon[trop:]
	}
	p.cond.Broadcast()
	p.mu.Unlock()
	if p.enr != nil {
		p.enr.sortie(b)
	}
}

// terminer closes the seat on the line's error.
func (p *Place) terminer(err error) {
	p.mu.Lock()
	if p.err == nil {
		p.err = err
	}
	p.cond.Broadcast()
	p.mu.Unlock()
	if p.enr != nil {
		p.enr.clore()
	}
}

func (p *Place) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.tampon) == 0 && p.err == nil && !p.fermee {
		p.cond.Wait()
	}
	if len(p.tampon) > 0 {
		n := copy(b, p.tampon)
		p.tampon = p.tampon[n:]
		return n, nil
	}
	if p.err != nil {
		return 0, p.err
	}
	return 0, io.EOF
}

// ligneAuClavier returns the line if p has the keyboard; the hub takes a
// free keyboard. perdu: keystroke from the hub without the keyboard,
// ignored.
func (p *Place) ligneAuClavier() (l io.ReadWriteCloser, perdu bool, err error) {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.places, p) || s.ligne == nil {
		return nil, false, io.ErrClosedPipe
	}
	if s.clavier == nil && p.hub {
		s.clavier = p
	}
	if s.clavier != p {
		if p.hub {
			return nil, true, nil
		}
		return nil, false, ErrSansClavier
	}
	return s.ligne, false, nil
}

func (p *Place) Write(b []byte) (int, error) {
	l, perdu, err := p.ligneAuClavier()
	if perdu {
		return len(b), nil
	}
	if err != nil {
		return 0, err
	}
	p.s.ecriture.Lock()
	defer p.s.ecriture.Unlock()
	return l.Write(b)
}

// Close takes the seat out; the keyboard passes to the oldest remaining
// one and the line is closed when the last one leaves.
func (p *Place) Close() error {
	s := p.s
	s.mu.Lock()
	var aFermer io.ReadWriteCloser
	if i := slices.Index(s.places, p); i >= 0 {
		s.places = slices.Delete(s.places, i, i+1)
		if s.clavier == p {
			s.clavier = s.suivant(p)
		}
		if len(s.places) == 0 {
			aFermer, s.ligne = s.ligne, nil
		}
	}
	s.mu.Unlock()
	p.mu.Lock()
	p.fermee = true
	p.cond.Broadcast()
	p.mu.Unlock()
	if p.enr != nil {
		p.enr.clore()
	}
	if aFermer != nil {
		return aFermer.Close()
	}
	return nil
}

// Taille: a serial line has no size.
func (p *Place) Taille(cols, lignes int) error { return nil }

// PrendreLaMain gives the keyboard to p.
func (p *Place) PrendreLaMain() error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.places, p) {
		return io.ErrClosedPipe
	}
	s.clavier = p
	return nil
}

// RendreLaMain passes the keyboard, if p has it, to the oldest seat.
func (p *Place) RendreLaMain() error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clavier == p {
		s.clavier = s.suivant(p)
	}
	return nil
}

// Clavier says whether p has the keyboard.
func (p *Place) Clavier() bool {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.s.clavier == p
}

// Break sends a break on the line, reserved for the keyboard holder.
func (p *Place) Break() error {
	s := p.s
	s.mu.Lock()
	if !slices.Contains(s.places, p) || s.ligne == nil {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	if s.clavier != p {
		s.mu.Unlock()
		return ErrSansClavier
	}
	l := s.ligne
	s.mu.Unlock()
	b, ok := l.(interface{ Break() error })
	if !ok {
		return errors.ErrUnsupported
	}
	s.ecriture.Lock()
	defer s.ecriture.Unlock()
	return b.Break()
}

// ConsoleLocale lets a technician of the box into the port's room, for
// the local web page.
func (f *Fournisseur) ConsoleLocale(port string, utilisateurID int64, identifiant string, cols, lignes int) (*Place, error) {
	s, err := f.salle(port)
	if err != nil {
		return nil, err
	}
	return s.entrer(false, utilisateurID, identifiant, cols, lignes)
}
