package main

import (
	"errors"
	"fmt"
	"io"
)

// etiquette tire le certificat de la page web (--certificat : web/cert.pem
// et web/cle.pem) ou écrit l'étiquette PDF du boîtier (--pdf <chemin>).
// Appelée par install.sh sous l'utilisateur relais. Tâche 15.
func etiquette(args []string, sortie io.Writer, dossier string) error {
	return fmt.Errorf("etiquette : %w", errors.ErrUnsupported)
}
