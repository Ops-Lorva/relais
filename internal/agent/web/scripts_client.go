package web

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
)

// permisEnModeClient dit si un script se propose en mode client (jalon 5,
// Périmètre) : publié « client », signé, sans paramètre fichier,
// identifiant ni mot de passe. Le moteur applique la même règle au
// lancement ; la page la vérifie elle aussi, avant de rien montrer.
func permisEnModeClient(s scripts.Script) bool {
	if s.Local || s.Public != "client" {
		return false
	}
	for _, p := range s.Manifeste.Parametres {
		switch p.Type {
		case "fichier", "identifiant", "mot_de_passe":
			return false
		}
	}
	return true
}

// listeClient : un gros bouton par script permis.
func (p *pageScripts) listeClient(w http.ResponseWriter, r *http.Request) {
	d := donneesListe{Client: true}
	for _, s := range p.moteur().Lister(false) {
		if permisEnModeClient(s) {
			d.Scripts = append(d.Scripts, s)
		}
	}
	p.a.afficher(w, r, "scripts", Page{Titre: "box.scripts.title", Nav: "scripts", Donnees: d})
}
