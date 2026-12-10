package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Prepared operations in client mode (milestone 6, decision 6): a title,
// a "Démarrer" button, then the steps as lights and a final line. The
// client chooses nothing: only the identifier of the shown operation is
// read from the form, and a parameter is never displayed.

// rafraichissementOperation, in seconds, during the start and the
// execution.
const rafraichissementOperation = 2

func monterOperations(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /operation", a.pageOperation)
	mux.HandleFunc("POST /operation/demarrer", a.demarrerOperation)
}

// operationCourante returns the operation to show to the client, if
// there is one.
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

// etapeOperation is a step as a light.
type etapeOperation struct {
	Libelle, Etat string
}

type donneesOperation struct {
	Operation *operations.Vue
	Etapes    []etapeOperation
}

// enMouvement: start or execution, the page reloads.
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

// demarrerOperation starts operation id, as prepared.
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
