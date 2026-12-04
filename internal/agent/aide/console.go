package aide

import "errors"

// casser envoie un break série, console seulement (relais_break).
func (s *session) casser() error {
	if s.nature != "console" {
		return errors.New("break : console seulement")
	}
	b, ok := s.t.(interface{ Break() error })
	if !ok {
		return errors.New("break : non pris en charge par ce port")
	}
	return b.Break()
}
