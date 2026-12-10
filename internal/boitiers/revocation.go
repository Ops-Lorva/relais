package boitiers

import (
	"log"
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// revoquer serves POST /devices/{id}/revoke: the box is marked revoked
// (its token stays in the database, refused), its WireGuard peer removed
// and its connection closed. The sheet's second button sends confirm=1.
func revoquer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	b, ok, err := boitierVisible(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	if r.PostFormValue("confirm") != "1" {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "devices.revoke.error.unconfirmed"))
		return
	}
	maintenant := time.Now()
	res, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET revoque_le = ? WHERE id = ? AND revoque_le IS NULL`, maintenant.Unix(), b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	if d.Tunnel != nil && d.Tunnel.Actif() {
		if err := d.Tunnel.RetirerPair(ctx, b.ID); err != nil {
			log.Printf("boitiers: pair de %s : %v", b.Nom, err)
		}
	}
	if d.Agents != nil {
		d.Agents.Fermer(b.ID, "boîtier révoqué")
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &b.ID, "devices.audit.revoked", ""); err != nil {
		log.Printf("boitiers: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{
		Type: evenements.BoitierRevoque, Quand: maintenant, BoitierID: &b.ID,
		ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"nom": b.Nom},
	})
	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}
