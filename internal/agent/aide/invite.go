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

// Reading from the device; variables for the tests.
var (
	// calme: the prompt is only recognised after this silence from the
	// device, so as not to see it in a line cut between two reads.
	calme = 200 * time.Millisecond
	// maxRecu bounds what the agent keeps from a device that is not read.
	maxRecu = 4 << 20
)

var (
	errDelai  = errors.New("délai dépassé sans l'invite attendue")
	errFermee = errors.New("session fermée par l'équipement")
	// motifPlus: pagination (Cisco "--More--", Juniper "---(more)---").
	motifPlus = regexp.MustCompile(`(?i)-- ?more ?--|---\(more[^)]*\)---`)
)

// session is the link of an execution to its device.
type session struct {
	nature string // "console" | "ssh" | "telnet"
	t      io.ReadWriteCloser
	fin    string // line ending sent

	cmd sync.Mutex // one command at a time; protects ligne, echap, secrets

	mu     sync.Mutex
	recu   []byte
	err    error
	signal chan struct{}

	ligne   []byte // current line, already cleaned
	echap   int    // ANSI escape sequence in progress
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

// prendre returns what has arrived since the last call.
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

// envoyerSecret sends ligne and masks its echo: the whole line, and its
// last word (the secret of "… secret X") if it looks like one.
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
	// Longest first: a line before the word it contains.
	slices.SortFunc(s.secrets, func(a, b string) int { return len(b) - len(a) })
}

func (s *session) masquer(l string) string {
	for _, v := range s.secrets {
		l = strings.ReplaceAll(l, v, Masque)
	}
	return l
}

// ecran appends b to the screen: carriage returns, NUL, ANSI sequences
// and control characters removed, backspace applied to the current line;
// each complete line is passed to complete.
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

// lireJusque reads the device until one of the patterns recognises the
// current line (or, failing that, the last non-empty line) after a
// silence; returns its rank. The lines read, prompt included, are passed
// to sortie (masked, final "\n"). Pagination is skipped automatically.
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

// attendre: relais_attendre_invite.
func (s *session) attendre(motif *regexp.Regexp, delai time.Duration, sortie func(string)) error {
	_, err := s.lireJusque([]*regexp.Regexp{motif}, delai, sortie)
	if errors.Is(err, errDelai) {
		return fmt.Errorf("%w (%v, motif %q)", err, delai, motif.String())
	}
	return err
}
