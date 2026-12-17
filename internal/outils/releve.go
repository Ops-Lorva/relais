package outils

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Releve is the last scan a box completed on a target while on a site.
type Releve struct {
	Hotes              []agentproto.HoteScan
	Le                 int64
	BoitierID          int64
	Boitier, Execution string
}

// DernierReleve returns the last scan finished without error on the site
// (outils_executions.site_id: a moved box leaves its scans behind) on the
// target (a subnet, as the hub normalises it), and false if there is none.
func DernierReleve(ctx context.Context, d *app.Deps, siteID int64, cible string) (Releve, bool, error) {
	var v Releve
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT e.id, e.fini_le, e.resultat, b.id, b.nom FROM outils_executions e
		JOIN boitiers b ON b.id = e.boitier_id
		WHERE e.site_id = ? AND e.type = 'scan' AND e.fini_le IS NOT NULL AND e.erreur IS NULL AND e.resultat IS NOT NULL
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

// DerniersPorts returns the last port scan finished without error by a
// box of the site on the target, and false if there is none.
func DerniersPorts(ctx context.Context, d *app.Deps, siteID int64, cible string) (Releve, bool, error) {
	var v Releve
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT e.id, e.fini_le, e.resultat, b.id, b.nom FROM outils_executions e
		JOIN boitiers b ON b.id = e.boitier_id
		WHERE e.site_id = ? AND e.type = 'scan' AND e.fini_le IS NOT NULL AND e.erreur IS NULL AND e.resultat IS NOT NULL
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

// ScanEnCours returns the box and the execution of a scan in progress by
// a box of the site on the target, and false if there is none.
func ScanEnCours(ctx context.Context, d *app.Deps, siteID int64, cible string) (boitierID int64, execution string, ok bool, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT b.id, e.id FROM outils_executions e JOIN boitiers b ON b.id = e.boitier_id
		WHERE e.site_id = ? AND e.type = 'scan' AND e.fini_le IS NULL AND json_extract(e.params, '$.cible') = ?
		ORDER BY e.lance_le DESC LIMIT 1`, siteID, cible).Scan(&boitierID, &execution)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return boitierID, execution, err == nil, err
}

// PrefixeScanMin: a scan targets a subnet of at least this length.
const PrefixeScanMin = prefixeScanMin
