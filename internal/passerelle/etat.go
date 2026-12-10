package passerelle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/connexions"
)

// archPaquets: architectures of the agent's packages (scripts/paquet.sh).
var archPaquets = map[string]bool{"amd64": true, "arm64": true, "armhf": true}

// majBonjour records the version, the host name, the architecture and the
// state received in bonjour.
func (p *Passerelle) majBonjour(ctx context.Context, boitierID int64, b agentproto.Bonjour, vu int64) error {
	tx, err := p.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE boitiers SET version_agent = ?, nom_hote = ?, vu_le = ? WHERE id = ?`,
		b.VersionAgent, b.NomHote, vu, boitierID); err != nil {
		return err
	}
	// Lite mode: recorded, never cleared by a later bonjour.
	if b.Mode == agentproto.ModeLite {
		if _, err := tx.ExecContext(ctx, `UPDATE boitiers SET mode = ? WHERE id = ?`, agentproto.ModeLite, boitierID); err != nil {
			return err
		}
	}
	// Package architecture (agent 0.5.0 and later); otherwise, that of the
	// pairing log (majagent) stays.
	if archPaquets[b.Arch] {
		if _, err := tx.ExecContext(ctx, `UPDATE boitiers SET arch = ? WHERE id = ?`, b.Arch, boitierID); err != nil {
			return err
		}
	}
	if err := ecrireEtat(ctx, tx, boitierID, b.Etat, p.maintenant().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// majEtat records an etat message.
func (p *Passerelle) majEtat(ctx context.Context, boitierID int64, e agentproto.Etat) error {
	tx, err := p.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ecrireEtat(ctx, tx, boitierID, e, p.maintenant().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// ecrireEtat mirrors the box's state: network, ports (an unreported port
// goes to without an adapter or an answer, it keeps its name and its read
// name; name read by the probe recorded). The devices a 0.6.1 agent still
// sends are ignored without error.
func ecrireEtat(ctx context.Context, tx *sql.Tx, boitierID int64, e agentproto.Etat, maintenant int64) error {
	reseau, err := json.Marshal(e.Reseau)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE boitiers SET reseau_json = ? WHERE id = ?`, string(reseau), boitierID); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE ports_console SET adaptateur = 0, repond = 0, maj_le = ? WHERE boitier_id = ?`,
		maintenant, boitierID); err != nil {
		return err
	}
	for _, port := range e.Ports {
		if port.ID == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond, vitesse, serie, maj_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (boitier_id, port_id) DO UPDATE SET
				nom = excluded.nom, adaptateur = excluded.adaptateur, repond = excluded.repond,
				vitesse = excluded.vitesse, serie = excluded.serie, maj_le = excluded.maj_le`,
			boitierID, port.ID, port.Nom, port.Adaptateur, port.Repond, port.Vitesse, port.Serie, maintenant); err != nil {
			return err
		}
		// Name read by the probe (agent 0.7.0); absent (agent 0.6.1, nothing
		// read), the read name stays. A name that is not a clean host name is
		// ignored.
		if port.Hostname != "" {
			err := connexions.NoterNomLuDans(ctx, tx, boitierID, "console:"+port.ID, port.Hostname)
			if err != nil && !errors.Is(err, connexions.ErrNom) && !errors.Is(err, connexions.ErrInconnue) {
				return err
			}
		}
	}

	// Devices (agent 0.6.1, e.Equipements): ignored, the hub no longer keeps
	// an inventory (0.7 redesign).
	return nil
}
