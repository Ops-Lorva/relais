package systeme

import "errors"

// Appliquer relit dossier/systeme/demande.json, la valide en entier,
// génère les fichiers sous racine ("/" en production, un dossier de test
// sinon), les applique par x et écrit le résultat. Tâche 2.
func Appliquer(dossier string, x Executeur, racine string) (Resultat, error) {
	return Resultat{}, errors.ErrUnsupported
}
