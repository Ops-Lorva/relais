package clesssh

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// compteTech est le compte des techniciens sur le boîtier : une connexion
// SSH anonyme (utilisateur_id 0, sans empreinte) est à son nom.
const compteTech = "tech"

// recevoir traite une connexion SSH remontée par le boîtier : ligne dans
// connexions_ssh, journal au nom du propriétaire de la clé (du compte tech
// pour une connexion anonyme) et, à l'entrée, événement boitier.ssh.
func (s *service) recevoir(boitierID int64, m agentproto.Message) {
	var c agentproto.SSHConnexion
	if err := m.Lire(&c); err != nil {
		log.Printf("clesssh: boîtier %d : ssh.connexion illisible : %v", boitierID, err)
		return
	}
	if err := s.connexion(context.Background(), boitierID, c); err != nil {
		log.Printf("clesssh: boîtier %d : %v", boitierID, err)
	}
}

func (s *service) connexion(ctx context.Context, boitierID int64, c agentproto.SSHConnexion) error {
	if c.Action != "entree" && c.Action != "sortie" {
		return fmt.Errorf("action %q inconnue", c.Action)
	}
	// Le propriétaire annoncé n'est cru que si la clé est (ou a été) la
	// sienne : la liste du boîtier a pu changer pendant une coupure.
	var utilisateurID *int64
	var nom string
	if c.UtilisateurID > 0 && c.Empreinte != "" {
		var id int64
		err := s.d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom FROM utilisateurs u
			WHERE u.id = ? AND EXISTS (SELECT 1 FROM cles_ssh c WHERE c.utilisateur_id = u.id AND c.empreinte = ?)`,
			c.UtilisateurID, c.Empreinte).Scan(&id, &nom)
		switch {
		case err == nil:
			utilisateurID = &id
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	if _, err := s.d.DB.ExecContext(ctx, `INSERT INTO connexions_ssh (boitier_id, utilisateur_id, empreinte, origine, action, quand, recu_le)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, boitierID, utilisateurID, c.Empreinte, c.Origine, c.Action, c.Quand, time.Now().Unix()); err != nil {
		return err
	}

	detail := detailAnnonce(c, reglages.Fuseau(ctx, s.d))
	action := "journal.ssh_login"
	if c.Action == "sortie" {
		action = "journal.ssh_logout"
	}
	acteur := nom
	anonyme := c.UtilisateurID == 0 && c.Empreinte == ""
	switch {
	case anonyme:
		// Le boîtier ne sait pas quelle clé sshd a acceptée (jalon 3).
		acteur = compteTech
	case utilisateurID == nil:
		action = "journal.ssh_unknown"
		var err error
		if acteur, err = nomBoitier(ctx, s.d.DB, boitierID); err != nil {
			return err
		}
		detail = fmt.Sprintf("%s · %d %s · %s", c.Action, c.UtilisateurID, c.Empreinte, detail)
	}
	if err := journal.Ecrire(ctx, s.d.DB, utilisateurID, acteur, &boitierID, action, detail); err != nil {
		return err
	}
	if c.Action != "entree" {
		return nil
	}
	e := evenements.Evenement{
		Type: evenements.BoitierSSH, Quand: time.Now(), BoitierID: &boitierID,
		Detail: map[string]string{"origine": c.Origine},
	}
	switch {
	case utilisateurID != nil:
		e.SujetID, e.ActeurID, e.Acteur = utilisateurID, utilisateurID, nom
	case anonyme:
		e.Acteur = compteTech
	}
	s.d.Evenements.Publier(e)
	return nil
}

// detailAnnonce rend l'adresse source et l'heure annoncées par le boîtier,
// dans le fuseau du hub.
func detailAnnonce(c agentproto.SSHConnexion, loc *time.Location) string {
	if c.Quand == 0 {
		return c.Origine
	}
	return c.Origine + " · " + time.Unix(c.Quand, 0).In(loc).Format("2006-01-02 15:04:05 MST")
}

func nomBoitier(ctx context.Context, db *sql.DB, boitierID int64) (string, error) {
	var nom string
	err := db.QueryRowContext(ctx, `SELECT nom FROM boitiers WHERE id = ?`, boitierID).Scan(&nom)
	return nom, err
}
