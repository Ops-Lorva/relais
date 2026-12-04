package web

import "net/http"

// monterScriptsClient monte les scripts permis en mode client : gros
// boutons, étapes en voyants, aucune sortie brute.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 8.
func monterScriptsClient(mux *http.ServeMux, a *appli) {}

// monterScriptsTechnicien monte les scripts du mode technicien : liste
// (publiés, locaux), formulaire, exécution en direct, dépôt d'un script
// local, clés en attente de confiance.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 8.
func monterScriptsTechnicien(mux *http.ServeMux, a *appli) {}
