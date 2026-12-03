// Package outils lance les outils d'un boîtier depuis sa fiche (ping,
// traceroute, DNS, scan, capture), relaie leur sortie et garde sur le hub,
// chiffrés au repos, les captures et les résultats de scan.
package outils

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Register monte les pages des outils (/devices/{id}/tools). Bouchon
// jusqu'à la tâche 5 du jalon 4 : aucune route.
func Register(mux *http.ServeMux, d *app.Deps) {}
