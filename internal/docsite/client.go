package docsite

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/app"
)

// A client account reads the documentation without what belongs to the
// technicians: the loaders below blank, for it, the credential attached
// to a device (name and id), whether a Wi-Fi has a password, the survey (made by a box, named
// after it, linked to its tool run) and the automatic survey's box. This
// is done where the data is read, not in the templates.

// forClient says whether the request's account is a client.
func forClient(ctx context.Context) bool {
	return app.UtilisateurDe(ctx).IsClient()
}

// scrubEquipment removes from e what a client does not read.
func scrubEquipment(ctx context.Context, e *Equipement) {
	if forClient(ctx) {
		e.IdentifiantID, e.Identifiant = 0, ""
	}
}

// scrubWifi removes from w what a client does not read.
func scrubWifi(ctx context.Context, w *Wifi) {
	if forClient(ctx) {
		w.AvecMotDePasse = false
	}
}

// scrubNetwork removes from r what a client does not read.
func scrubNetwork(ctx context.Context, r *Reseau) {
	if forClient(ctx) {
		r.Survey = SurveySchedule{}
	}
}
