package passerelle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/connexions"
)

// archPaquets : architectures des paquets de l'agent (scripts/paquet.sh).
var archPaquets = map[string]bool{"amd64": true, "arm64": true, "armhf": true}

// majBonjour enregistre la version, le nom d'hôte, l'architecture et l'état
// reçus dans bonjour.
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
	// Architecture du paquet (agent 0.5.0 et suivants) ; sinon, celle du
	// journal d'appairage (majagent) reste.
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

// majEtat enregistre un message etat.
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

// ecrireEtat reflète l'état du boîtier : réseau, ports (un port non signalé
// passe sans adaptateur ni réponse, il garde son nom et son nom lu ; nom
// lu par la sonde noté). Les équipements qu'un agent 0.6.1 envoie encore
// sont ignorés sans erreur.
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
		// Nom lu par la sonde (agent 0.7.0) ; absent (agent 0.6.1, rien de
		// lu), le nom lu reste. Un nom qui n'est pas un nom d'hôte propre
		// est ignoré.
		if port.Hostname != "" {
			err := connexions.NoterNomLuDans(ctx, tx, boitierID, "console:"+port.ID, port.Hostname)
			if err != nil && !errors.Is(err, connexions.ErrNom) && !errors.Is(err, connexions.ErrInconnue) {
				return err
			}
		}
	}

	// Équipements (agent 0.6.1, e.Equipements) : ignorés, le hub ne tient
	// plus d'inventaire (refonte 0.7).
	return nil
}
