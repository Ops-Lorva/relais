package agent

import (
	"errors"
	"io"
	"log"
	"slices"
	"sync"
)

// ErrSansClavier : la place n'a pas le clavier (frappe ou Break refusés).
var ErrSansClavier = errors.New("clavier tenu par un autre")

// tamponPlace borne la sortie gardée pour une place qui ne lit pas : au
// delà, le plus ancien est perdu, pour que personne ne bloque la salle.
const tamponPlace = 1 << 20

// Salle partage la console d'un port entre le hub et la page web locale :
// la ligne série est ouverte une fois, chacun voit la sortie, un seul
// détenteur du clavier à la fois. Le premier arrivé a le clavier ; une
// place locale le prend et le rend explicitement ; le hub, qui n'a pas de
// message pour le prendre, le reçoit quand il est rendu ou libre.
type Salle struct {
	port        string
	ouvrir      func() (io.ReadWriteCloser, error)
	enregistrer bool
	dossier     string // dossier d'état ; vide : rien enregistré

	mu      sync.Mutex
	ligne   io.ReadWriteCloser
	places  []*Place // par ordre d'arrivée
	clavier *Place

	ecriture sync.Mutex // une frappe à la fois sur la ligne
}

// NouvelleSalle rend la salle du port ; ouvrir ouvre la ligne série ;
// enregistrer garde les sessions locales en asciicast v2 (sessions/).
func NouvelleSalle(port string, ouvrir func() (io.ReadWriteCloser, error), enregistrer bool) *Salle {
	return &Salle{port: port, ouvrir: ouvrir, enregistrer: enregistrer}
}

// entrer fait entrer une place : celle du hub (une seule à la fois) ou
// celle d'un technicien du boîtier. La ligne est ouverte au premier.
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

// lire distribue la sortie de la ligne à chaque place, jusqu'à son erreur.
func (s *Salle) lire(l io.ReadWriteCloser) {
	b := make([]byte, 4096)
	for {
		n, err := l.Read(b)
		s.mu.Lock()
		if s.ligne != l {
			// Fermée par le départ du dernier : rien à signaler.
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

// suivant rend la place la plus ancienne autre que p, ou nil ; s.mu tenu.
func (s *Salle) suivant(p *Place) *Place {
	for _, q := range s.places {
		if q != p {
			return q
		}
	}
	return nil
}

// Place est la présence d'une personne dans une salle : un terminal qui
// satisfait local.Terminal.
type Place struct {
	s   *Salle
	hub bool
	enr *enregistrementLocal

	mu     sync.Mutex
	cond   *sync.Cond
	tampon []byte
	err    error // fin de la ligne
	fermee bool
}

// recevoir ajoute une sortie de la ligne ; s.mu tenu.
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

// terminer clôt la place sur l'erreur de la ligne.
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

// ligneAuClavier rend la ligne si p a le clavier ; le hub prend un clavier
// libre. perdu : frappe du hub sans le clavier, ignorée.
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

// Close fait sortir la place ; le clavier passe au plus ancien restant et
// la ligne est fermée au départ du dernier.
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

// Taille : une ligne série n'a pas de taille.
func (p *Place) Taille(cols, lignes int) error { return nil }

// PrendreLaMain donne le clavier à p.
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

// RendreLaMain passe le clavier, s'il est à p, à la place la plus ancienne.
func (p *Place) RendreLaMain() error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clavier == p {
		s.clavier = s.suivant(p)
	}
	return nil
}

// Clavier dit si p a le clavier.
func (p *Place) Clavier() bool {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.s.clavier == p
}

// Break envoie un break sur la ligne, réservé au détenteur du clavier.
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

// ConsoleLocale fait entrer un technicien du boîtier dans la salle du port,
// pour la page web locale.
func (f *Fournisseur) ConsoleLocale(port string, utilisateurID int64, identifiant string, cols, lignes int) (*Place, error) {
	s, err := f.salle(port)
	if err != nil {
		return nil, err
	}
	return s.entrer(false, utilisateurID, identifiant, cols, lignes)
}
