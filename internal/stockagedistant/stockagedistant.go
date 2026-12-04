// Package stockagedistant tient le stockage de chaque équipement distant
// (systèmes de fichiers, fichiers en service, inactifs, autres) lu par
// @stockage et @fichier, et dit si un fichier rentre (jalon 6, tâche 3).
//
// Bouchon de la tâche 0 : les signatures sont le contrat. Suppression sur
// l'équipement : jamais sans case d'accord explicite, et seulement des
// fichiers inactif. stockagedistant n'importe pas equipements (qui
// l'importe pour Ingerer) : sa relecture passe par
// executions.ScriptDeRole et LancerSysteme.
package stockagedistant

import (
	"context"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// Fichier est un fichier lu sur l'équipement (@fichier).
type Fichier struct {
	FS, Nom string
	Taille  int64
	Etat    string // lignes.Etats : en_service, inactif, autre
}

// Register monte la page du stockage d'un équipement (tâche 3).
func Register(mux *http.ServeMux, d *app.Deps) {}

// Ingerer range les lignes @stockage et @fichier de l'exécution execID,
// lues sur l'équipement (résolu par equipements.Ingerer) ; les autres
// types sont ignorés.
func Ingerer(ctx context.Context, d *app.Deps, equipementID int64, execID string, l []lignes.Ligne) error {
	return nil
}

// Rentre dit si un fichier de taille octets rentre sur l'équipement
// (dernière lecture) ; sinon, manque octets à libérer, et les fichiers
// inactifs dont la suppression suffirait (aSupprimer, vide si même eux ne
// suffisent pas). Lecture inconnue : ok faux, manque 0.
func Rentre(ctx context.Context, d *app.Deps, equipementID, taille int64) (ok bool, manque int64, aSupprimer []Fichier, err error) {
	return false, 0, nil, nil
}
