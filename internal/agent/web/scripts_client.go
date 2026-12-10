package web

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
)

// permisEnModeClient says whether a script is offered in client mode
// (milestone 5, Scope): published "client", signed, without a file,
// credential or password parameter. The engine applies the same rule at
// start; the page checks it too, before showing anything.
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

// listeClient: one big button per allowed script.
func (p *pageScripts) listeClient(w http.ResponseWriter, r *http.Request) {
	d := donneesListe{Client: true}
	for _, s := range p.moteur().Lister(false) {
		if permisEnModeClient(s) {
			d.Scripts = append(d.Scripts, s)
		}
	}
	p.a.afficher(w, r, "scripts", Page{Titre: "box.scripts.title", Nav: "scripts", Donnees: d})
}
