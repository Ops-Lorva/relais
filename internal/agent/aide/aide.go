// Package aide est la bibliothèque d'aide des scripts, côté agent :
// sessions vers l'équipement (console par la salle du port, SSH, telnet),
// une par exécution, et « relais-agent aide <commande> » appelée par
// relais.sh et relais.py (docs/scripts.md).
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 5.
package aide

import (
	"errors"
	"io"
)

// ErrNonImplemente : bouchon, tâche 5 du jalon 5.
var ErrNonImplemente = errors.New("aide : non implémenté")

// Commandes de « relais-agent aide » (docs/scripts.md).
var Commandes = []string{"connect", "envoyer", "envoyer-secret", "attendre-invite", "console-login", "break", "deposer", "ip-vers", "fin"}

// Commande exécute « relais-agent aide <args> » pour le script en cours :
// joint l'agent par $RELAIS_SOCKET avec $RELAIS_JETON. Le code de sortie
// suit docs/scripts.md.
func Commande(args []string, entree io.Reader, sortie io.Writer) error {
	return ErrNonImplemente
}
