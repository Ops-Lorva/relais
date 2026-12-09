// Package web est la page web locale du boîtier, servie par l'agent : HTTP
// sur le Wi‑Fi de gestion, HTTPS sur eth0 (certificat du boîtier). Mode
// client sans connexion ; mode technicien par identifiant puis PIN. Même
// feuille de style que le hub (internal/statique). Tout passe par
// local.Service. Tâches 10 (socle, client) et 11 (pages technicien).
package web

import (
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// appli est l'état partagé des pages.
type appli struct {
	s        local.Service
	dossier  string // état de l'agent : web/cert.pem, web/cle.pem
	sessions *sessions
	cert     certificat
	scripts  *pageScripts // exécutions suivies, listes lues (scripts.go)
}

func nouvelleAppli(s local.Service, dossier string) *appli {
	a := &appli{s: s, dossier: dossier, sessions: nouvellesSessions()}
	a.sessions.delaiCle = func() time.Duration { return time.Duration(s.Reglages().CleDelai) * time.Minute }
	return a
}

// Nouveau rend le gestionnaire de la page web locale. Une requête sans
// interface d'arrivée (voir Servir) est prise pour venue du Wi‑Fi de
// gestion.
func Nouveau(s local.Service, dossier string) http.Handler {
	return nouvelleAppli(s, dossier).gestionnaire()
}

// gestionnaire monte les pages : celles du mode client (monterClient) ;
// toute autre route est une page technicien (monterTechnicien), qui exige
// une session.
func (a *appli) gestionnaire() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", statique.Handler())
	monterClient(mux, a)
	tech := http.NewServeMux()
	monterTechnicien(tech, a)
	mux.Handle("/", a.exigerTechnicien(tech))
	return a.entetes(a.avecSession(mux))
}
