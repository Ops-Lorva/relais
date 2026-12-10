// Package notifications sends the hub's events and the invitations by
// mail and by webhook. The sendings go through a persisted queue, sealed
// payload, that a worker empties with retries: a broken target delays
// neither the others nor the event's emitter.
package notifications

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Demarrer subscribes the notifications to the event bus and starts the
// sendings' worker, until the end of ctx. The sendings left pending by a
// hub stop go out again.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	servicesMu.Lock()
	services[d] = s
	servicesMu.Unlock()
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if ctx.Err() != nil {
			return
		}
		if err := s.recevoir(ctx, e); err != nil && ctx.Err() == nil {
			log.Printf("notifications: %s : %v", e.Type, err)
		}
	})
	go func() {
		s.boucle(ctx)
		servicesMu.Lock()
		if services[d] == s {
			delete(services, d)
		}
		servicesMu.Unlock()
	}()
}

// Register mounts the notifications pages.
func Register(mux *http.ServeMux, d *app.Deps) { monterPages(mux, d) }

// EnvoyerInvitation queues the invitation link for the user, in their
// language; envoyee is false if no mail is configured (the link is then
// to be passed on by hand).
func EnvoyerInvitation(ctx context.Context, d *app.Deps, utilisateurID int64, lien string) (envoyee bool, err error) {
	if !SMTPConfigure(ctx, d) {
		return false, nil
	}
	var dest destinataire
	err = d.DB.QueryRowContext(ctx, `SELECT id, email, nom, langue FROM utilisateurs WHERE id = ?`, utilisateurID).
		Scan(&dest.id, &dest.email, &dest.nom, &dest.langue)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("notifications: utilisateur inconnu")
	}
	if err != nil {
		return false, err
	}
	sujet, texte := messageInvitation(dest.langue, dest.nom, lien)
	s := serviceDe(d)
	if s == nil {
		s = nouveauService(d)
	}
	miseEnForme := htmlMail(dest.langue, sujet, i18n.T(dest.langue, "notifications.invitation.text", dest.nom), nil, tonInfo, lien,
		i18n.T(dest.langue, "notifications.invitation.button"), i18n.T(dest.langue, "notifications.invitation.expiry"))
	if err := s.mettreEnFileMail(ctx, dest, "invitation", sujet, texte+pied(dest.langue, "", ""), miseEnForme); err != nil {
		return false, err
	}
	return true, nil
}
