package aide

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// delaiRelance: without a prompt during this delay, the identification
// sends a carriage return (silent console, prompt already read).
var delaiRelance = 2 * time.Second

var (
	motifUtilisateur       = regexp.MustCompile(`(?i)(user ?name|login) *: *$`)
	motifMotDePasse        = regexp.MustCompile(`(?i)password *: *$`)
	motifPrivilegie        = regexp.MustCompile(`# *$`)
	motifUtilisateurSimple = regexp.MustCompile(`> *$`)
	motifRefus             = regexp.MustCompile(`(?i)% *(login invalid|authentication failed|access denied|bad (passwords?|secrets?))|login incorrect`)
)

// login identifies the session with ident (USER, PASS, ENABLE) up to
// privileged mode: Username:, Password:, >, enable (relais_console_login,
// and relais_connect ID). A missing or refused credential:
// ErrIdentifiantRefuse.
func (s *session) login(ident map[string]string, delai time.Duration) error {
	limite := time.Now().Add(delai)
	motifs := []*regexp.Regexp{motifUtilisateur, motifMotDePasse, motifPrivilegie, motifUtilisateurSimple}
	var utilisateur, motDePasse, enable, motDePasseEnable bool
	for _, k := range []string{"PASS", "ENABLE"} {
		if ident[k] != "" {
			s.garderSecret(ident[k])
		}
	}
	envoyerSecret := func(v string) error {
		if v == "" {
			return ErrIdentifiantRefuse
		}
		return s.envoyer(v)
	}
	for etape := 0; etape < 20; etape++ {
		var vu strings.Builder
		pas := min(delaiRelance, time.Until(limite))
		if pas <= 0 {
			return errors.New("identification : pas d'invite de l'équipement")
		}
		k, err := s.lireJusque(motifs, pas, func(l string) { vu.WriteString(l) })
		if errors.Is(err, errDelai) {
			if err := s.envoyer(""); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("identification : %w", err)
		}
		if (utilisateur || motDePasse || enable) && motifRefus.MatchString(vu.String()) && k != 2 {
			return ErrIdentifiantRefuse
		}
		switch k {
		case 0: // Username:
			if utilisateur || ident["USER"] == "" {
				return ErrIdentifiantRefuse
			}
			utilisateur, motDePasse = true, false
			err = s.envoyer(ident["USER"])
		case 1: // Password:
			if enable {
				if motDePasseEnable {
					return ErrIdentifiantRefuse
				}
				motDePasseEnable = true
				v := ident["ENABLE"]
				if v == "" {
					v = ident["PASS"]
				}
				err = envoyerSecret(v)
			} else {
				if motDePasse {
					return ErrIdentifiantRefuse
				}
				motDePasse = true
				err = envoyerSecret(ident["PASS"])
			}
		case 2: // #
			return nil
		case 3: // >
			if enable {
				return ErrIdentifiantRefuse
			}
			enable = true
			err = s.envoyer("enable")
		}
		if err != nil {
			return err
		}
	}
	return ErrIdentifiantRefuse
}
