package aide

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Lecture de l'équipement ; variables pour les tests.
var (
	// calme : l'invite n'est reconnue qu'après ce silence de l'équipement,
	// pour ne pas la voir dans une ligne coupée entre deux lectures.
	calme = 200 * time.Millisecond
	// maxRecu borne ce que l'agent garde d'un équipement non lu.
	maxRecu = 4 << 20
)

var (
	errDelai  = errors.New("délai dépassé sans l'invite attendue")
	errFermee = errors.New("session fermée par l'équipement")
	// motifPlus : pagination (Cisco « --More-- », Juniper « ---(more)--- »).
	motifPlus = regexp.MustCompile(`(?i)-- ?more ?--|---\(more[^)]*\)---`)
)

// session est le lien d'une exécution vers son équipement.
type session struct {
	nature string // "console" | "ssh" | "telnet"
	t      io.ReadWriteCloser
	fin    string // fin de ligne envoyée

	cmd sync.Mutex // une commande à la fois ; protège ligne, echap, secrets

	mu     sync.Mutex
	recu   []byte
	err    error
	signal chan struct{}

	ligne   []byte // ligne en cours, déjà nettoyée
	echap   int    // séquence d'échappement ANSI en cours
	secrets []string
	ferme   sync.Once
}

func nouvelleSession(nature string, t io.ReadWriteCloser) *session {
	s := &session{nature: nature, t: t, fin: "\r", signal: make(chan struct{}, 1)}
	if nature == "telnet" {
		s.fin = "\r\n"
	}
	go s.lire()
	return s
}

func (s *session) lire() {
	b := make([]byte, 4096)
	for {
		n, err := s.t.Read(b)
		s.mu.Lock()
		s.recu = append(s.recu, b[:n]...)
		if trop := len(s.recu) - maxRecu; trop > 0 {
			s.recu = s.recu[trop:]
		}
		if err != nil {
			s.err = err
		}
		s.mu.Unlock()
		select {
		case s.signal <- struct{}{}:
		default:
		}
		if err != nil {
			return
		}
	}
}

// prendre rend ce qui est arrivé depuis le dernier appel.
func (s *session) prendre() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.recu
	s.recu = nil
	return b, s.err
}

func (s *session) fermer() { s.ferme.Do(func() { s.t.Close() }) }

func (s *session) envoyer(ligne string) error {
	if _, err := io.WriteString(s.t, ligne+s.fin); err != nil {
		return fmt.Errorf("envoi à l'équipement : %w", err)
	}
	return nil
}

// envoyerSecret envoie ligne et en masque l'écho : la ligne entière, et
// son dernier mot (le secret de « … secret X ») s'il en a l'air.
func (s *session) envoyerSecret(ligne string) error {
	s.garderSecret(ligne)
	if i := strings.LastIndexAny(ligne, " \t"); i >= 0 && utf8.RuneCountInString(ligne[i+1:]) >= 4 {
		s.garderSecret(ligne[i+1:])
	}
	return s.envoyer(ligne)
}

func (s *session) garderSecret(v string) {
	if strings.TrimSpace(v) == "" || slices.Contains(s.secrets, v) {
		return
	}
	s.secrets = append(s.secrets, v)
	// Le plus long d'abord : une ligne avant le mot qu'elle contient.
	slices.SortFunc(s.secrets, func(a, b string) int { return len(b) - len(a) })
}

func (s *session) masquer(l string) string {
	for _, v := range s.secrets {
		l = strings.ReplaceAll(l, v, Masque)
	}
	return l
}

// ecran ajoute b à l'écran : retours chariot, NUL, séquences ANSI et
// caractères de contrôle retirés, retour arrière appliqué à la ligne en
// cours ; chaque ligne complète est rendue à complete.
func (s *session) ecran(b []byte, complete func(string)) {
	for _, c := range b {
		switch {
		case s.echap == 1:
			s.echap = 0
			if c == '[' {
				s.echap = 2
			}
		case s.echap == 2:
			if c >= 0x40 && c <= 0x7e {
				s.echap = 0
			}
		case c == 0x1b:
			s.echap = 1
		case c == '\b' || c == 0x7f:
			if len(s.ligne) > 0 {
				_, n := utf8.DecodeLastRune(s.ligne)
				s.ligne = s.ligne[:len(s.ligne)-n]
			}
		case c == '\n':
			complete(string(s.ligne))
			s.ligne = s.ligne[:0]
		case c < 0x20 && c != '\t':
		default:
			s.ligne = append(s.ligne, c)
		}
	}
}

// lireJusque lit l'équipement jusqu'à ce qu'un des motifs reconnaisse la
// ligne en cours (ou, à défaut, la dernière ligne non vide) après un
// silence ; rend son rang. Les lignes lues, invite comprise, sont rendues
// à sortie (masquées, « \n » final). La pagination est passée seule.
func (s *session) lireJusque(motifs []*regexp.Regexp, delai time.Duration, sortie func(string)) (int, error) {
	limite := time.Now().Add(delai)
	dernier := time.Now()
	derniere := ""
	emettre := func(l string) {
		sortie(s.masquer(l) + "\n")
		if strings.TrimSpace(l) != "" {
			derniere = l
		}
	}
	vider := func() {
		if len(s.ligne) > 0 {
			emettre(string(s.ligne))
			s.ligne = s.ligne[:0]
		}
	}
	for {
		b, err := s.prendre()
		if len(b) > 0 {
			s.ecran(b, emettre)
			dernier = time.Now()
		}
		if loc := motifPlus.FindIndex(s.ligne); loc != nil {
			s.ligne = s.ligne[:loc[0]]
			if _, err := io.WriteString(s.t, " "); err != nil {
				vider()
				return -1, fmt.Errorf("%w : %v", errFermee, err)
			}
			dernier = time.Now()
			continue
		}
		if time.Since(dernier) >= calme {
			for i, m := range motifs {
				if len(s.ligne) > 0 && m.Match(s.ligne) {
					vider()
					return i, nil
				}
			}
			if len(s.ligne) == 0 && derniere != "" {
				for i, m := range motifs {
					if m.MatchString(derniere) {
						return i, nil
					}
				}
			}
		}
		if err != nil {
			vider()
			return -1, fmt.Errorf("%w (%v)", errFermee, err)
		}
		reste := time.Until(limite)
		if reste <= 0 {
			vider()
			return -1, errDelai
		}
		attente := reste
		if c := calme - time.Since(dernier); c > 0 && c < attente {
			attente = c
		}
		t := time.NewTimer(attente)
		select {
		case <-s.signal:
		case <-t.C:
		}
		t.Stop()
	}
}

// attendre : relais_attendre_invite.
func (s *session) attendre(motif *regexp.Regexp, delai time.Duration, sortie func(string)) error {
	_, err := s.lireJusque([]*regexp.Regexp{motif}, delai, sortie)
	if errors.Is(err, errDelai) {
		return fmt.Errorf("%w (%v, motif %q)", err, delai, motif.String())
	}
	return err
}
