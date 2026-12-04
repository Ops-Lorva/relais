package deuxfa

import (
	"context"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// pasPurge : période de la purge des défis WebAuthn expirés.
const pasPurge = time.Hour

// Demarrer lance, jusqu'à l'annulation de ctx, la purge périodique des
// défis WebAuthn expirés (PurgerDefis).
func Demarrer(ctx context.Context, d *app.Deps) {
	go func() {
		t := time.NewTicker(pasPurge)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if _, err := PurgerDefis(ctx, d, now); err != nil {
					log.Printf("deuxfa: purge des défis : %v", err)
				}
			}
		}
	}()
}

// PurgerDefis supprime les défis WebAuthn expirés à now (ceux que
// consommerDefi refuse déjà), utilisés ou non, et rend leur nombre. Seule
// suppression de la table : un défi encore valable n'est jamais touché.
func PurgerDefis(ctx context.Context, d *app.Deps, now time.Time) (int64, error) {
	res, err := d.DB.ExecContext(ctx, `DELETE FROM defis_webauthn WHERE expire_le <= ?`, now.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
