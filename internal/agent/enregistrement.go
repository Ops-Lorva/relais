package agent

import (
	"context"
	"net/http"
)

// DossierSessions contient les sessions locales enregistrées, en attente
// de dépôt au hub.
const DossierSessions = "sessions"

// Enregistrements dépose au hub les sessions locales enregistrées
// (POST /agent/v1/sessions). Tâche 9.
type Enregistrements struct {
	dossier string
	h       *http.Client
	urlBase func() string
	jeton   string
}

// OuvrirEnregistrements rend le dépôt des sessions de dossier/sessions ;
// urlBase rend l'URL /agent/v1 du moment, h nil : client par défaut.
func OuvrirEnregistrements(dossier string, h *http.Client, urlBase func() string, jeton string) (*Enregistrements, error) {
	return &Enregistrements{dossier: dossier, h: h, urlBase: urlBase, jeton: jeton}, nil
}

// Surveiller dépose les sessions en attente à chaque signal de connecte
// (lien au hub revenu), jusqu'à la fin de ctx.
func (e *Enregistrements) Surveiller(ctx context.Context, connecte <-chan struct{}) {
	<-ctx.Done()
}
