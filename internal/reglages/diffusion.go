package reglages

import (
	"context"
	"log"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// diffuser pousse les réglages courants à tous les boîtiers connectés.
func diffuser(ctx context.Context, d *app.Deps) error {
	m, err := messageCourant(ctx, d)
	if err != nil {
		return err
	}
	d.Agents.Diffuser(m)
	return nil
}

func messageCourant(ctx context.Context, d *app.Deps) (agentproto.Message, error) {
	r, err := Courants(ctx, d)
	if err != nil {
		return agentproto.Message{}, err
	}
	return agentproto.Nouveau(agentproto.TReglages, r)
}

// brancher envoie les réglages courants à chaque boîtier qui se connecte.
func brancher(d *app.Deps) {
	d.Agents.SurConnexion(func(boitierID int64) {
		m, err := messageCourant(context.Background(), d)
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
