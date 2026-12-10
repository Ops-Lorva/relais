// Package transferts prepares the library's files on a box and serves
// them to it through /agent/v1/files/{id}. A file's identifier in the
// protocol is the library's: a preparation is for a (box, file) pair.
package transferts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// DureeMax bounds the service window of a preparation.
const DureeMax = 24 * time.Hour

var (
	// ErrIntrouvable: box or file unknown, revoked, or invisible to the user.
	ErrIntrouvable = errors.New("transferts: introuvable")
	// ErrHorsLigne: the box has no open agent connection.
	ErrHorsLigne = errors.New("transferts: boîtier hors ligne")
	// ErrDuree: service window outside ]0, DureeMax].
	ErrDuree = errors.New("transferts: durée refusée")
	// ErrElevation: sensitive file, request without elevation.
	ErrElevation = errors.New("transferts: fichier sensible, élévation requise")
	// ErrSensible: sensitive file refused for this box or this user (other
	// site, or missing right to act on its site).
	ErrSensible = errors.New("transferts: fichier sensible refusé")
	// ErrAutreSite: the file is filed in a site's tree, the box is not of
	// this site; seen as not found by the pages.
	ErrAutreSite = fmt.Errorf("transferts: fichier d'un autre site : %w", ErrIntrouvable)
	// ErrLite: the box runs the lite agent, which serves no file.
	ErrLite = errors.New("transferts: lite agent")
)

// fichier is what the hub tells the box of a file to prepare.
type fichier struct {
	nom, sha512, md5, chemin string
	taille                   int64
}

func lireFichier(ctx context.Context, db *sql.DB, id int64) (fichier, error) {
	var f fichier
	err := db.QueryRowContext(ctx, `SELECT nom, taille, sha512, md5, chemin FROM fichiers WHERE id = ?`, id).
		Scan(&f.nom, &f.taille, &f.sha512, &f.md5, &f.chemin)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrIntrouvable
	}
	return f, err
}

// ControlerSensible says whether the file is filed in a sensitive folder
// (or under one of them) and, if so, checks that it can go to a box of
// site boitierSite (nil: without a site): request under elevation
// (ErrElevation otherwise), u can act on the file's site and the box is
// of that same site (ErrSensible otherwise; a file filed outside any
// site, configuration from before the default site: admin, to a box
// without a site or of the default site, which succeeds them).
// ErrIntrouvable if the file does not exist.
// Every path that sends a file to a box goes through here: Preparer, and
// the operations that record their transfer themselves.
func ControlerSensible(ctx context.Context, db *sql.DB, u *app.Utilisateur, boitierSite *int64, fichierID int64) (bool, error) {
	var site sql.NullInt64
	var sensible sql.NullInt64
	err := db.QueryRowContext(ctx, `WITH RECURSIVE ascendants (id, parent_id, sensible) AS (
			SELECT d.id, d.parent_id, d.sensible FROM dossiers d JOIN fichiers f ON f.dossier_id = d.id WHERE f.id = ?
			UNION ALL
			SELECT d.id, d.parent_id, d.sensible FROM dossiers d JOIN ascendants a ON d.id = a.parent_id
		) SELECT (SELECT d.site_id FROM dossiers d JOIN fichiers f ON f.dossier_id = d.id WHERE f.id = ?), MAX(sensible) FROM ascendants`,
		fichierID, fichierID).Scan(&site, &sensible)
	if err != nil {
		return false, err
	}
	if !sensible.Valid {
		return false, ErrIntrouvable
	}
	if sensible.Int64 == 0 {
		return false, nil
	}
	if !auth.Eleve(ctx) {
		return true, ErrElevation
	}
	var siteFichier *int64
	if site.Valid {
		siteFichier = &site.Int64
	}
	memeSite := siteFichier != nil && boitierSite != nil && *siteFichier == *boitierSite
	if siteFichier == nil {
		memeSite = boitierSite == nil
		if !memeSite {
			bureau, err := store.SiteParDefaut(ctx, db)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return true, err
			}
			memeSite = err == nil && *boitierSite == bureau
		}
	}
	if !memeSite || !auth.PeutAgir(u, siteFichier) || !u.Peut(droits.FichiersSite) {
		return true, ErrSensible
	}
	return true, nil
}

// Preparer asks the box to download the file and serve it for duree;
// returns the transfer's identifier. A file already ready on the box does
// not open a new transfer: the ready transfer's window is extended (the
// box, which has it cached, does not download it again).
func Preparer(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID, fichierID int64, duree time.Duration) (int64, error) {
	if duree <= 0 || duree > DureeMax {
		return 0, ErrDuree
	}
	var nom string
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT nom, site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&nom, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrIntrouvable
	}
	if err != nil {
		return 0, err
	}
	var siteID *int64
	if site.Valid {
		siteID = &site.Int64
	}
	if !auth.PeutVoirSite(u, siteID) {
		return 0, ErrIntrouvable
	}
	if d.Agents != nil && d.Agents.Lite(boitierID) {
		return 0, ErrLite
	}
	f, err := lireFichier(ctx, d.DB, fichierID)
	if err != nil {
		return 0, err
	}
	sensible, err := ControlerSensible(ctx, d.DB, u, siteID, fichierID)
	if err != nil {
		return 0, err
	}
	// A file of a site's tree only goes to a box of this site, whatever the
	// role.
	var siteFichier sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT o.site_id FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.id = ?`,
		fichierID).Scan(&siteFichier); err != nil {
		return 0, err
	}
	if siteFichier.Valid && (siteID == nil || *siteID != siteFichier.Int64) {
		return 0, ErrAutreSite
	}
	if d.Agents == nil || !d.Agents.EnLigne(boitierID) {
		return 0, ErrHorsLigne
	}
	maintenant := time.Now()
	jusqua := maintenant.Add(duree).Unix()
	m, err := agentproto.Nouveau(agentproto.TFichierPreparer, agentproto.FichierPreparer{
		ID: fichierID, Nom: f.nom, Taille: f.taille, SHA512: f.sha512, MD5: f.md5, Jusqua: jusqua})
	if err != nil {
		return 0, err
	}

	action := "transfers.audit.extended"
	var id int64
	err = d.DB.QueryRowContext(ctx, `SELECT id FROM transferts
		WHERE boitier_id = ? AND fichier_id = ? AND annule_le IS NULL AND pret_le IS NOT NULL AND erreur IS NULL
		ORDER BY id DESC LIMIT 1`, boitierID, fichierID).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		action = "transfers.audit.prepared"
		res, err := d.DB.ExecContext(ctx, `INSERT INTO transferts (boitier_id, fichier_id, demande_par, demande_le, jusqua) VALUES (?, ?, ?, ?, ?)`,
			boitierID, fichierID, u.ID, maintenant.Unix(), jusqua)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	case err != nil:
		return 0, err
	default:
		if _, err := d.DB.ExecContext(ctx, `UPDATE transferts SET jusqua = MAX(jusqua, ?) WHERE id = ?`, jusqua, id); err != nil {
			return 0, err
		}
	}
	if err := d.Agents.Envoyer(boitierID, m); err != nil {
		// Gone in the meantime: the preparation stays, in error.
		if _, e := d.DB.ExecContext(ctx, `UPDATE transferts SET erreur = 'hors ligne' WHERE id = ?`, id); e != nil {
			log.Printf("transferts: %d : %v", id, e)
		}
		return 0, ErrHorsLigne
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &boitierID, action, f.nom); err != nil {
		log.Printf("transferts: journal : %v", err)
	}
	if sensible {
		if err := JournaliserSensible(ctx, d.DB, u, boitierID, f.nom); err != nil {
			log.Printf("transferts: journal : %v", err)
		}
	}
	return id, nil
}

// JournaliserSensible records in the log the sending of sensitive file
// nom to the box, like its download.
func JournaliserSensible(ctx context.Context, db *sql.DB, u *app.Utilisateur, boitierID int64, nom string) error {
	return journal.Ecrire(ctx, db, &u.ID, u.Nom, &boitierID, "library.audit.sensitive_sent", nom)
}

// Brancher subscribes the transfers to the boxes' responses: fichier.pret
// and fichier.erreur update the last preparation of the (box, file) pair
// and are recorded in the log.
func Brancher(d *app.Deps) {
	if d.Agents == nil {
		return
	}
	d.Agents.SurMessage(agentproto.TFichierPret, func(boitierID int64, m agentproto.Message) {
		var p agentproto.FichierPret
		if err := m.Lire(&p); err != nil {
			log.Printf("transferts: fichier.pret illisible du boîtier %d : %v", boitierID, err)
			return
		}
		conclure(d, boitierID, p.ID, "")
	})
	d.Agents.SurMessage(agentproto.TFichierErreur, func(boitierID int64, m agentproto.Message) {
		var e agentproto.FichierErreur
		if err := m.Lire(&e); err != nil {
			log.Printf("transferts: fichier.erreur illisible du boîtier %d : %v", boitierID, err)
			return
		}
		raison := e.Raison
		if raison == "" {
			raison = "?"
		}
		if len(raison) > 200 {
			raison = raison[:200]
		}
		conclure(d, boitierID, e.ID, raison)
	})
}

// conclure marks the last (box, file) preparation ready, or in error if
// raison is not empty. Without a preparation, nothing.
func conclure(d *app.Deps, boitierID, fichierID int64, raison string) {
	ctx := context.Background()
	var id int64
	err := d.DB.QueryRowContext(ctx, `SELECT id FROM transferts WHERE boitier_id = ? AND fichier_id = ? AND annule_le IS NULL ORDER BY id DESC LIMIT 1`,
		boitierID, fichierID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		log.Printf("transferts: réponse du boîtier %d pour le fichier %d, sans préparation", boitierID, fichierID)
		return
	}
	if err != nil {
		log.Printf("transferts: %v", err)
		return
	}
	var nom, boitier string
	d.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT nom FROM fichiers WHERE id = ?), ''), COALESCE((SELECT nom FROM boitiers WHERE id = ?), '')`,
		fichierID, boitierID).Scan(&nom, &boitier)
	action := "transfers.audit.ready"
	if raison == "" {
		_, err = d.DB.ExecContext(ctx, `UPDATE transferts SET pret_le = ?, erreur = NULL WHERE id = ?`, time.Now().Unix(), id)
	} else {
		action = "transfers.audit.failed"
		nom += " : " + raison
		_, err = d.DB.ExecContext(ctx, `UPDATE transferts SET erreur = ?, pret_le = NULL WHERE id = ?`, raison, id)
	}
	if err != nil {
		log.Printf("transferts: %d : %v", id, err)
		return
	}
	if err := journal.Ecrire(ctx, d.DB, nil, boitier, &boitierID, action, nom); err != nil {
		log.Printf("transferts: journal : %v", err)
	}
}
