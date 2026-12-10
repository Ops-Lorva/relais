package deuxfa

import (
	"context"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// pasPurge: period of the purge of expired WebAuthn challenges.
const pasPurge = time.Hour

// Demarrer starts, until ctx is cancelled, the periodic purge of expired
// WebAuthn challenges (PurgerDefis).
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

// PurgerDefis deletes the WebAuthn challenges expired at now (those that
// consommerDefi already refuses), used or not, and returns their number.
// The only deletion from the table: a still-valid challenge is never
// touched.
func PurgerDefis(ctx context.Context, d *app.Deps, now time.Time) (int64, error) {
	res, err := d.DB.ExecContext(ctx, `DELETE FROM defis_webauthn WHERE expire_le <= ?`, now.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
