package passerelle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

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
// lu par la sonde noté), équipements par
// numéro de série, rattachés au site actuel du boîtier.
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

	var siteID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ?`, boitierID).Scan(&siteID); err != nil {
		return err
	}
	for _, eq := range e.Equipements {
		if eq.Serie == "" {
			continue
		}
		connexions := eq.Connexions
		if connexions == nil {
			connexions = []string{}
		}
		cj, err := json.Marshal(connexions)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO equipements (serie, nom, modele, version, adresse_gestion, source, connexions_json, boitier_id, port_id, site_id, vu_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (serie) DO UPDATE SET
				nom = excluded.nom, modele = excluded.modele, version = excluded.version,
				adresse_gestion = excluded.adresse_gestion, source = excluded.source,
				connexions_json = excluded.connexions_json, boitier_id = excluded.boitier_id,
				port_id = excluded.port_id, site_id = excluded.site_id, vu_le = excluded.vu_le`,
			eq.Serie, eq.Nom, eq.Modele, eq.Version, eq.AdresseGestion, eq.Source, string(cj),
			boitierID, portConsole(eq.Connexions), siteID, maintenant); err != nil {
			return err
		}
	}
	return nil
}

// portConsole rend le port de la première connexion "console:<port>", ou NULL.
func portConsole(connexions []string) sql.NullString {
	for _, c := range connexions {
		if port, ok := strings.CutPrefix(c, "console:"); ok && port != "" {
			return sql.NullString{String: port, Valid: true}
		}
	}
	return sql.NullString{}
}
