package web

import (
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// rafraichissement des voyants du mode client, en secondes.
const rafraichissement = 5

// monterClient monte les pages sans connexion : voyants, choix d'un profil
// préparé, connexion technicien, réglages, hub. Tâche 10.
func monterClient(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /{$}", a.pageClient)
	mux.HandleFunc("POST /profil/activer", a.activerProfil)
	mux.HandleFunc("POST /profil/confirmer", a.confirmerProfil)
	monterConnexion(mux, a)
	monterReglages(mux, a)
	monterHub(mux, a)
	monterScriptsClient(mux, a)
	monterOperations(mux, a)
}

// voyant est un voyant du mode client : ok, warn, ko ou off.
type voyant struct {
	Libelle, Detail, Etat string
}

type donneesClient struct {
	Voyants []voyant
	Profils []agentproto.Profil
	Profil  agentproto.ProfilEtat
	// Operation : opération préparée à montrer, nil sans elle.
	Operation *operations.Vue
}

// voyants : alimentation, réseau, hub, et le câble de chaque port.
func (a *appli) voyants(r *http.Request) []voyant {
	e, h := a.s.Etat(), a.s.Hub()
	_, pe := a.s.Profils()
	l := []voyant{{Libelle: i18n.T(langueDe(r), "box.client.power"), Etat: "ok"}}

	res := voyant{Libelle: i18n.T(langueDe(r), "box.client.network"), Detail: e.Reseau.Profil, Etat: "ko"}
	switch {
	case pe.Etat == "essai":
		res.Etat, res.Detail = "warn", i18n.T(langueDe(r), "box.client.trial", pe.Nom)
	case len(e.Reseau.Adresses) > 0:
		res.Etat = "ok"
		if res.Detail == "" {
			res.Detail = e.Reseau.Adresses[0]
		}
	}
	l = append(l, res)

	hub := voyant{Libelle: i18n.T(langueDe(r), "box.client.hub")}
	switch {
	case !h.Provisionne:
		hub.Etat, hub.Detail = "off", i18n.T(langueDe(r), "box.hub.unpaired")
	case h.EnLigne:
		hub.Etat, hub.Detail = "ok", i18n.T(langueDe(r), "box.hub.online")
	default:
		hub.Etat, hub.Detail = "ko", i18n.T(langueDe(r), "box.hub.offline")
	}
	l = append(l, hub)

	for _, p := range e.Ports {
		v := voyant{Libelle: p.ID, Detail: p.Nom, Etat: "off"}
		switch {
		case p.Adaptateur && p.Repond:
			v.Etat = "ok"
		case p.Adaptateur:
			v.Etat, v.Detail = "ko", i18n.T(langueDe(r), "box.client.cable_silent")
		}
		l = append(l, v)
	}
	if len(e.Ports) == 0 {
		l = append(l, voyant{Libelle: i18n.T(langueDe(r), "box.client.cable"), Detail: i18n.T(langueDe(r), "box.client.no_port"), Etat: "off"})
	}
	return l
}

func (a *appli) pageClient(w http.ResponseWriter, r *http.Request) {
	p, pe := a.s.Profils()
	a.afficher(w, r, "client", Page{
		Titre: "box.client.title", Nav: "client", Rafraichir: rafraichissement,
		Donnees: donneesClient{Voyants: a.voyants(r), Profils: p.Liste, Profil: pe, Operation: a.operationCourante()},
		Message: messageRetour(r), Erreur: r.URL.Query().Get("erreur") != "",
	})
}

// messageRetour traduit le compte rendu d'une action passé dans l'URL :
// une clé connue seulement.
func messageRetour(r *http.Request) string {
	q := r.URL.Query()
	switch {
	case q.Get("ok") == "activer":
		return i18n.T(langueDe(r), "box.client.activated")
	case q.Get("ok") == "confirmer":
		return i18n.T(langueDe(r), "box.client.confirmed")
	case q.Get("erreur") == "profil":
		return i18n.T(langueDe(r), "box.client.profile_error")
	case q.Get("erreur") == "hub":
		return i18n.T(langueDe(r), "box.operation.hub_unreachable")
	case q.Get("erreur") == "occupe":
		return i18n.T(langueDe(r), "box.operation.busy")
	case q.Get("erreur") == "operation":
		return i18n.T(langueDe(r), "box.operation.unavailable")
	}
	return ""
}

// activerProfil active un profil préparé à l'essai : sans confirmation
// locale, retour au précédent en 90 s. Jamais pendant une opération
// préparée.
func (a *appli) activerProfil(w http.ResponseWriter, r *http.Request) {
	if err := a.s.ActiverProfil(identiteOuClient(r), r.PostFormValue("nom")); err != nil {
		if errors.Is(err, local.ErrOperationEnCours) {
			http.Redirect(w, r, "/?erreur=occupe", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/?erreur=profil", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?ok=activer", http.StatusSeeOther)
}

func (a *appli) confirmerProfil(w http.ResponseWriter, r *http.Request) {
	if err := a.s.ConfirmerProfil(identiteOuClient(r)); err != nil {
		http.Redirect(w, r, "/?erreur=profil", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?ok=confirmer", http.StatusSeeOther)
}
