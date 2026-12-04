package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Opérations préparées en mode client (jalon 6, décision 6) : un titre,
// un bouton « Démarrer », puis les étapes en voyants et une ligne finale.
// Le client ne choisit rien : seul l'identifiant de l'opération montrée
// est lu dans le formulaire, et jamais un paramètre n'est affiché.

// rafraichissementOperation, en secondes, pendant le démarrage et
// l'exécution.
const rafraichissementOperation = 2

func monterOperations(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /operation", a.pageOperation)
	mux.HandleFunc("POST /operation/demarrer", a.demarrerOperation)
}

// operationCourante rend l'opération à montrer au client, s'il y en a une.
func (a *appli) operationCourante() *operations.Vue {
	ops := a.s.Operations()
	if ops == nil {
		return nil
	}
	v, ok := ops.Courante()
	if !ok {
		return nil
	}
	return &v
}

// etapeOperation est une étape en voyant.
type etapeOperation struct {
	Libelle, Etat string
}

type donneesOperation struct {
	Operation *operations.Vue
	Etapes    []etapeOperation
}

// enMouvement : démarrage ou exécution, la page se recharge.
func enMouvement(v *operations.Vue) bool {
	return v != nil && (v.Etat == operations.EtatDemarrage || v.Etat == operations.EtatEnCours)
}

func (a *appli) pageOperation(w http.ResponseWriter, r *http.Request) {
	v := a.operationCourante()
	if v == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := donneesOperation{Operation: v}
	for _, e := range v.Etapes {
		etat := "off"
		switch e.Statut {
		case agentproto.StatutOK:
			etat = "ok"
		case agentproto.StatutKO:
			etat = "ko"
		case agentproto.StatutEnCours:
			etat = "warn"
		}
		d.Etapes = append(d.Etapes, etapeOperation{Libelle: e.Libelle, Etat: etat})
	}
	p := Page{Titre: "box.operation.title", Nav: "client", Donnees: d}
	if enMouvement(v) {
		p.Rafraichir = rafraichissementOperation
	}
	a.afficher(w, r, "operation", p)
}

// demarrerOperation démarre l'opération id, telle que préparée.
func (a *appli) demarrerOperation(w http.ResponseWriter, r *http.Request) {
	ops := a.s.Operations()
	id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if ops == nil || err != nil {
		http.Redirect(w, r, "/?erreur=operation", http.StatusSeeOther)
		return
	}
	switch err := ops.Demarrer(id); {
	case err == nil:
		a.s.Journal(identiteOuClient(r), "operation.demarrer", strconv.FormatInt(id, 10))
		http.Redirect(w, r, "/operation", http.StatusSeeOther)
	case errors.Is(err, operations.ErrHubInjoignable):
		http.Redirect(w, r, "/?erreur=hub", http.StatusSeeOther)
	case errors.Is(err, operations.ErrOccupe):
		http.Redirect(w, r, "/?erreur=occupe", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/?erreur=operation", http.StatusSeeOther)
	}
}
