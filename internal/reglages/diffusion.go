package reglages

import (
	"context"
	"database/sql"
	"log"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// diffuser pushes to each connected (non-revoked, non-lite) box its settings: the
// current settings, management Wi‑Fi according to its override. One
// message per box, never a common message followed by a correction: the
// box only applies one value.
func diffuser(ctx context.Context, d *app.Deps) error {
	r, err := Courants(ctx, d)
	if err != nil {
		return err
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, wifi_gestion FROM boitiers WHERE revoque_le IS NULL`)
	if err != nil {
		return err
	}
	surcharges := map[int64]sql.NullInt64{}
	for rows.Next() {
		var id int64
		var g sql.NullInt64
		if err := rows.Scan(&id, &g); err != nil {
			rows.Close()
			return err
		}
		surcharges[id] = g
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A lite box takes no settings: skipped, without an error. Asked once
	// the rows are closed: the gateway may query the database, and the
	// store has a single connection.
	for id := range surcharges {
		if !d.Agents.EnLigne(id) || d.Agents.Lite(id) {
			delete(surcharges, id)
		}
	}
	for id, g := range surcharges {
		m, err := agentproto.Nouveau(agentproto.TReglages, pour(r, g))
		if err == nil {
			err = d.Agents.Envoyer(id, m)
		}
		if err != nil {
			log.Printf("reglages: envoi au boîtier %d : %v", id, err)
		}
	}
	return nil
}

// pour returns r for a box with override g (NULL: global setting).
func pour(r agentproto.Reglages, g sql.NullInt64) agentproto.Reglages {
	if g.Valid {
		r.WifiDesactive = g.Int64 == 0
	}
	return r
}

// CourantsPour returns the settings pushed to the box, secrets in clear.
func CourantsPour(ctx context.Context, d *app.Deps, boitierID int64) (agentproto.Reglages, error) {
	r, err := Courants(ctx, d)
	if err != nil {
		return r, err
	}
	var g sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT wifi_gestion FROM boitiers WHERE id = ?`, boitierID).Scan(&g)
	if err != nil && err != sql.ErrNoRows {
		return r, err
	}
	return pour(r, g), nil
}

func messageCourant(ctx context.Context, d *app.Deps, boitierID int64) (agentproto.Message, error) {
	r, err := CourantsPour(ctx, d, boitierID)
	if err != nil {
		return agentproto.Message{}, err
	}
	return agentproto.Nouveau(agentproto.TReglages, r)
}

// brancher sends the current settings to each box that connects, a lite
// box excepted.
func brancher(d *app.Deps) {
	d.Agents.SurConnexion(func(boitierID int64) {
		if d.Agents.Lite(boitierID) {
			return
		}
		m, err := messageCourant(context.Background(), d, boitierID)
		if err == nil {
			err = d.Agents.Envoyer(boitierID, m)
		}
		if err != nil {
			log.Printf("reglages: envoi au boîtier %d : %v", boitierID, err)
		}
	})
}

// application says on how many active boxes the version is applied and
// names those lagging behind; a lite box, which takes no settings, is not
// counted.
func application(ctx context.Context, d *app.Deps, version int64) (int, []string, error) {
	rows, err := d.DB.QueryContext(ctx,
		`SELECT nom, reglages_version >= ? FROM boitiers WHERE revoque_le IS NULL AND mode != ? ORDER BY nom COLLATE NOCASE`, version, agentproto.ModeLite)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	n := 0
	var retard []string
	for rows.Next() {
		var nom string
		var aJour bool
		if err := rows.Scan(&nom, &aJour); err != nil {
			return 0, nil, err
		}
		if aJour {
			n++
		} else {
			retard = append(retard, nom)
		}
	}
	return n, retard, rows.Err()
}
