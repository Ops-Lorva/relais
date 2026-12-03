package reglages

import (
	"context"
	"database/sql"
	"log"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// diffuser pousse à chaque boîtier connecté (non révoqué) ses réglages :
// les réglages courants, Wi‑Fi de gestion selon sa surcharge. Un message
// par boîtier, jamais un message commun suivi d'un correctif : le boîtier
// n'applique qu'une valeur.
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
		if d.Agents.EnLigne(id) {
			surcharges[id] = g
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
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

// pour rend r pour un boîtier de surcharge g (NULL : réglage global).
func pour(r agentproto.Reglages, g sql.NullInt64) agentproto.Reglages {
	if g.Valid {
		r.WifiDesactive = g.Int64 == 0
	}
	return r
}

// CourantsPour rend les réglages poussés au boîtier, secrets en clair.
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

// brancher envoie les réglages courants à chaque boîtier qui se connecte.
func brancher(d *app.Deps) {
	d.Agents.SurConnexion(func(boitierID int64) {
		m, err := messageCourant(context.Background(), d, boitierID)
		if err == nil {
			err = d.Agents.Envoyer(boitierID, m)
		}
		if err != nil {
			log.Printf("reglages: envoi au boîtier %d : %v", boitierID, err)
		}
	})
}

// application dit sur combien de boîtiers actifs la version est appliquée
// et nomme ceux en retard.
func application(ctx context.Context, d *app.Deps, version int64) (int, []string, error) {
	rows, err := d.DB.QueryContext(ctx,
		`SELECT nom, reglages_version >= ? FROM boitiers WHERE revoque_le IS NULL ORDER BY nom COLLATE NOCASE`, version)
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
