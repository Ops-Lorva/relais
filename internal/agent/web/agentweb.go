// Package web est la page web locale du boîtier, servie par l'agent : HTTP
// sur le Wi‑Fi de gestion, HTTPS sur eth0 (certificat du boîtier). Mode
// client sans connexion ; mode technicien par identifiant puis PIN. Même
// feuille de style que le hub (internal/statique). Tout passe par
// local.Service. Tâches 10 (socle, client) et 11 (pages technicien).
package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// appli est l'état partagé des pages.
type appli struct {
	s       local.Service
	dossier string // état de l'agent : web/cert.pem, web/cle.pem
}

// Nouveau rend le gestionnaire de la page web locale.
func Nouveau(s local.Service, dossier string) http.Handler {
	a := &appli{s: s, dossier: dossier}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", statique.Handler())
	monterClient(mux, a)
	monterTechnicien(mux, a)
	return mux
}

// Servir sert la page jusqu'à la fin de ctx : :80 sur les adresses wifi()
// (Wi‑Fi de gestion), :443 en HTTPS et :80 redirigé sur les adresses
// eth0(), selon le réglage web_reseau_client. Tâche 10.
func Servir(ctx context.Context, s local.Service, dossier string, wifi, eth0 func() []netip.Addr) error {
	return errors.ErrUnsupported
}
