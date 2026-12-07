package outils

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Releve est le dernier scan qu'un boîtier d'un site a mené à bien sur
// une cible.
type Releve struct {
	Hotes              []agentproto.HoteScan
	Le                 int64
	BoitierID          int64
	Boitier, Execution string
}

// DernierReleve rend le dernier scan fini sans erreur d'un boîtier du
// site sur la cible (un sous-réseau, tel que le hub le normalise), et
// faux s'il n'y en a pas.
func DernierReleve(ctx context.Context, d *app.Deps, siteID int64, cible string) (Releve, bool, error) {
	var v Releve
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT e.id, e.fini_le, e.resultat, b.id, b.nom FROM outils_executions e
		JOIN boitiers b ON b.id = e.boitier_id
		WHERE b.site_id = ? AND e.type = 'scan' AND e.fini_le IS NOT NULL AND e.erreur IS NULL AND e.resultat IS NOT NULL
		AND json_extract(e.params, '$.cible') = ?
		ORDER BY e.fini_le DESC, e.lance_le DESC LIMIT 1`, siteID, cible).Scan(&v.Execution, &v.Le, &scelle, &v.BoitierID, &v.Boitier)
	if errors.Is(err, sql.ErrNoRows) {
		return v, false, nil
	}
	if err != nil {
		return v, false, err
	}
	res, err := ouvrirResultat(d, scelle)
	if err != nil || res == nil {
		return v, false, err
	}
	v.Hotes = res.Hotes
	return v, true, nil
}

// DerniersPorts rend le dernier scan de ports fini sans erreur d'un
// boîtier du site sur la cible, et faux s'il n'y en a pas.
func DerniersPorts(ctx context.Context, d *app.Deps, siteID int64, cible string) (Releve, bool, error) {
	var v Releve
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT e.id, e.fini_le, e.resultat, b.id, b.nom FROM outils_executions e
		JOIN boitiers b ON b.id = e.boitier_id
		WHERE b.site_id = ? AND e.type = 'scan' AND e.fini_le IS NOT NULL AND e.erreur IS NULL AND e.resultat IS NOT NULL
		AND json_extract(e.params, '$.cible') = ? AND json_extract(e.params, '$.profil') = 'ports-courants'
		ORDER BY e.fini_le DESC, e.lance_le DESC LIMIT 1`, siteID, cible).Scan(&v.Execution, &v.Le, &scelle, &v.BoitierID, &v.Boitier)
	if errors.Is(err, sql.ErrNoRows) {
		return v, false, nil
	}
	if err != nil {
		return v, false, err
	}
	res, err := ouvrirResultat(d, scelle)
	if err != nil || res == nil {
		return v, false, err
	}
	v.Hotes = res.Hotes
	return v, true, nil
}

// ScanEnCours rend le boîtier et l'exécution d'un scan en cours d'un
// boîtier du site sur la cible, et faux s'il n'y en a pas.
func ScanEnCours(ctx context.Context, d *app.Deps, siteID int64, cible string) (boitierID int64, execution string, ok bool, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT b.id, e.id FROM outils_executions e JOIN boitiers b ON b.id = e.boitier_id
		WHERE b.site_id = ? AND e.type = 'scan' AND e.fini_le IS NULL AND json_extract(e.params, '$.cible') = ?
		ORDER BY e.lance_le DESC LIMIT 1`, siteID, cible).Scan(&boitierID, &execution)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return boitierID, execution, err == nil, err
}

// PrefixeScanMin : un scan vise un sous-réseau de cette longueur au moins.
const PrefixeScanMin = prefixeScanMin
